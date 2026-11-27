package httpapi

import (
	"context"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/lmwacn/CodexApi/internal/usage"
)

const auditTimeout = 3 * time.Second

type auditAttempt struct {
	store *usage.Store
	id    int64
}

func (api *handler) beginAudit(w http.ResponseWriter, r *http.Request, key string) auditAttempt {
	if api.options.Audit == nil {
		return auditAttempt{}
	}
	ip, peer := requestIPs(r, api.options.TrustedProxies)
	agent := r.UserAgent()
	if len(agent) > 1024 {
		agent = agent[:1024]
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), auditTimeout)
	defer cancel()
	id, err := api.options.Audit.Begin(ctx, usage.Request{KeyID: key, ClientIP: ip, PeerIP: peer, UserAgent: agent})
	if err != nil {
		log.Printf("无法记录生图请求: %v", err)
		return auditAttempt{}
	}
	w.Header().Set("X-Request-ID", strconv.FormatInt(id, 10))
	return auditAttempt{store: api.options.Audit, id: id}
}

func (a auditAttempt) setInput(ctx context.Context, input imageRequest, format string) {
	if a.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := a.store.SetInput(ctx, a.id, usage.Input{
		Prompt: input.Prompt, Requested: input.count(), ResponseFormat: format,
		ReferenceCount: len(input.references) + len(input.ReferenceKeys), ReferenceObjects: input.ReferenceKeys,
	}); err != nil {
		log.Printf("无法记录请求 %d 的输入: %v", a.id, err)
	}
}

func (a auditAttempt) setJob(ctx context.Context, jobID string) {
	if a.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := a.store.SetJob(ctx, a.id, jobID); err != nil {
		log.Printf("无法记录请求 %d 的任务 ID: %v", a.id, err)
	}
}

func (a auditAttempt) finish(ctx context.Context, result usage.Result) {
	if a.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditTimeout)
	defer cancel()
	if err := a.store.Finish(ctx, a.id, result); err != nil {
		log.Printf("无法记录请求 %d 的结果: %v", a.id, err)
	}
}

func auditImage(out imagegen.Output) usage.Image {
	image := usage.Image{Store: out.Ref.Store, Key: out.Ref.Key, Bytes: out.Bytes}
	if raw, err := url.Parse(out.URL); err == nil && raw.Scheme == "https" && raw.Host != "" {
		// 私有图片下载签名可直接授权访问，日志只保存对象地址。
		raw.RawQuery, raw.Fragment, raw.ForceQuery, raw.User = "", "", false, nil
		image.URL = raw.String()
	}
	return image
}
