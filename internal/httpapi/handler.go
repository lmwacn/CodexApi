package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"net/http"
	"net/netip"

	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/lmwacn/CodexApi/internal/usage"
)

type Options struct {
	Audit          *usage.Store
	TrustedProxies []netip.Prefix
	AdminTokenHash *[sha256.Size]byte
}

type handler struct {
	keys       Keyring
	images     *imagegen.Service
	references imagegen.ReferenceReader
	options    Options
}

func New(keys Keyring, images *imagegen.Service, references imagegen.ReferenceReader, options Options) http.Handler {
	api := &handler{keys: keys, images: images, references: references, options: options}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", api.generate)
	mux.HandleFunc("GET /v1/images/jobs/{id}", api.getJob)
	if options.AdminTokenHash != nil && options.Audit != nil {
		mux.HandleFunc("GET /v1/admin/keys", api.adminOnly(api.adminKeys))
		mux.HandleFunc("GET /v1/admin/usage", api.adminOnly(api.adminUsage))
		mux.HandleFunc("GET /v1/admin/requests", api.adminOnly(api.adminRequests))
	}
	return mux
}

func (api *handler) generate(w http.ResponseWriter, r *http.Request) {
	key, ok := api.authenticate(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	audit := api.beginAudit(w, r, key)
	result := usage.Result{Status: "rejected"}
	background := false
	defer func() {
		if !background {
			audit.finish(ctx, result)
		}
	}()
	reject := func(status int, message string) {
		result.HTTPStatus, result.Error = status, message
		writeError(w, status, message)
	}
	release, ok := api.images.TryAcquire()
	if !ok {
		reject(http.StatusTooManyRequests, "已有生图任务正在运行")
		return
	}

	input, err := readImageRequest(w, r)
	finish := func() {
		input.cleanup()
		release()
	}
	defer func() {
		if !background {
			finish()
		}
	}()
	if err != nil {
		reject(err.status, err.message)
		return
	}

	format, err := resolveFormat(input.ResponseFormat, input.count())
	if err != nil {
		audit.setInput(ctx, input, input.ResponseFormat)
		reject(err.status, err.message)
		return
	}
	audit.setInput(ctx, input, string(format))
	if format == linkFormat && !api.images.CanPublish() {
		reject(http.StatusServiceUnavailable, "未配置图片下载链接")
		return
	}
	if err := input.loadObjects(ctx, api.references); err != nil {
		reject(err.status, err.message)
		return
	}
	req := imagegen.Request{Prompt: input.Prompt, References: input.references, Count: input.count()}
	if req.Count > 1 {
		job, err := api.images.StartJob(ctx, req, key, func(job imagegen.Job) {
			images := make([]usage.Image, 0, len(job.Outputs))
			for _, out := range job.Outputs {
				images = append(images, auditImage(out))
			}
			audit.finish(ctx, usage.Result{
				JobID: job.ID, HTTPStatus: http.StatusAccepted, Status: job.Status,
				Generated: job.Generated, Delivered: job.Completed, Images: images, Error: job.Error,
			})
		}, finish)
		if err != nil {
			reject(http.StatusServiceUnavailable, "暂时无法创建生图任务")
			return
		}
		background = true
		audit.setJob(ctx, job.ID)
		writeAcceptedJob(w, job)
		return
	}

	fail := func(err error, timeout, failure string) {
		result.Status = "failed"
		switch {
		case errors.Is(err, context.Canceled):
			result.Status, result.Error = "canceled", "请求已取消"
		case errors.Is(err, context.DeadlineExceeded):
			reject(http.StatusGatewayTimeout, timeout)
		default:
			log.Printf("%s: %v", failure, err)
			reject(http.StatusBadGateway, failure)
		}
	}
	image, generated, genErr := api.images.Generate(ctx, req)
	result.Generated = generated
	if genErr != nil {
		fail(genErr, "Codex 生图超时", "Codex 未返回有效的 PNG")
		return
	}
	out := imagegen.Output{Bytes: len(image.Data)}
	if format == pngFormat {
		result.HTTPStatus, result.Status = http.StatusOK, "succeeded"
		result.Images = []usage.Image{auditImage(out)}
		if err := writeImage(w, image); err != nil {
			result.Status, result.Error = "failed", "写入 PNG 响应失败"
			return
		}
		result.Delivered = 1
		return
	}
	link, ref, publishErr := api.images.Publish(ctx, image)
	out.Ref, out.URL = ref, link.URL
	result.Images = []usage.Image{auditImage(out)}
	if publishErr != nil {
		fail(publishErr, "上传图片超时", "上传图片失败")
		return
	}
	result.HTTPStatus, result.Status, result.Delivered = http.StatusOK, "succeeded", 1
	writeDownloadLink(w, link)
}

func (api *handler) getJob(w http.ResponseWriter, r *http.Request) {
	key, ok := api.authenticate(w, r)
	if !ok {
		return
	}
	job, ok := api.images.Job(r.PathValue("id"), key)
	if !ok {
		writeError(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJob(w, job)
}

func (api *handler) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if id, ok := api.keys.authorize(r); ok {
		return id, true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "需要有效的 Bearer token")
	return "", false
}
