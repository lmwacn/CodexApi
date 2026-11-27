package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/lmwacn/CodexApi/internal/imagegen"
)

type handler struct {
	token      [sha256.Size]byte
	images     *imagegen.Service
	references imagegen.ReferenceReader
}

func New(token string, images *imagegen.Service, references imagegen.ReferenceReader) http.Handler {
	api := &handler{token: sha256.Sum256([]byte(token)), images: images, references: references}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", api.generate)
	mux.HandleFunc("GET /v1/images/jobs/{id}", api.getJob)
	return mux
}

func (api *handler) generate(w http.ResponseWriter, r *http.Request) {
	if !api.authenticate(w, r) {
		return
	}
	release, ok := api.images.TryAcquire()
	if !ok {
		writeError(w, http.StatusTooManyRequests, "已有生图任务正在运行")
		return
	}

	input, err := readImageRequest(w, r)
	finish := func() {
		input.cleanup()
		release()
	}
	background := false
	defer func() {
		if !background {
			finish()
		}
	}()
	if err != nil {
		writeError(w, err.status, err.message)
		return
	}

	format, err := resolveFormat(input.ResponseFormat, input.count())
	if err != nil {
		writeError(w, err.status, err.message)
		return
	}
	if format == linkFormat && !api.images.CanPublish() {
		writeError(w, http.StatusServiceUnavailable, "未配置图片下载链接")
		return
	}
	if err := input.loadObjects(r.Context(), api.references); err != nil {
		writeError(w, err.status, err.message)
		return
	}
	req := imagegen.Request{Prompt: input.Prompt, References: input.references, Count: input.count()}
	if req.Count > 1 {
		job, err := api.images.StartJob(r.Context(), req, finish)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "暂时无法创建生图任务")
			return
		}
		background = true
		writeAcceptedJob(w, job)
		return
	}

	image, genErr := api.images.Generate(r.Context(), req)
	if genErr != nil {
		writeStageError(w, genErr, "Codex 生图超时", "Codex 未返回有效的 PNG")
		return
	}
	if format == pngFormat {
		writeImage(w, image)
		return
	}
	link, publishErr := api.images.Publish(r.Context(), image)
	if publishErr != nil {
		writeStageError(w, publishErr, "上传图片超时", "上传图片失败")
		return
	}
	writeDownloadLink(w, link)
}

func (api *handler) getJob(w http.ResponseWriter, r *http.Request) {
	if !api.authenticate(w, r) {
		return
	}
	job, ok := api.images.Job(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJob(w, job)
}

func (api *handler) authenticate(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	headers := r.Header.Values("Authorization")
	if len(headers) == 1 && api.authorized(headers[0]) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "需要有效的 Bearer token")
	return false
}

func (api *handler) authorized(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	digest := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(digest[:], api.token[:]) == 1
}

func writeStageError(w http.ResponseWriter, err error, timeout, failure string) {
	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, timeout)
	default:
		log.Printf("%s: %v", failure, err)
		writeError(w, http.StatusBadGateway, failure)
	}
}
