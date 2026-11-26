package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	tokenEnv          = "CODEX_API_TOKEN"
	generationTimeout = 3 * time.Minute
	requestTimeout    = time.Minute
	maxBodyBytes      = 16 << 10
)

type imageAPI struct {
	token    [sha256.Size]byte
	codex    codexCLI
	images   *imageStore
	inFlight sync.Mutex
	jobMu    sync.Mutex
	jobs     map[string]imageJob
}

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP 监听地址")
	flag.Parse()

	token := os.Getenv(tokenEnv)
	if token == "" || len(strings.Fields(token)) != 1 || strings.TrimSpace(token) != token {
		log.Fatalf("请设置非空且不含空白的 %s", tokenEnv)
	}
	codex, err := findCodex()
	if err != nil {
		log.Fatal(err)
	}

	images, err := configureImageStore()
	if err != nil {
		log.Fatal(err)
	}
	api := &imageAPI{token: sha256.Sum256([]byte(token)), codex: codex, images: images, jobs: make(map[string]imageJob)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", api.generate)
	mux.HandleFunc("GET /v1/images/jobs/{id}", api.getJob)
	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       requestTimeout,
		WriteTimeout:      requestTimeout + generationTimeout + uploadTimeout + 15*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Printf("Codex 生图服务监听 %s", *addr)
	log.Fatal(server.ListenAndServe())
}

func (api *imageAPI) generate(w http.ResponseWriter, r *http.Request) {
	if !api.authenticate(w, r) {
		return
	}
	if !api.inFlight.TryLock() {
		writeError(w, http.StatusTooManyRequests, "已有生图任务正在运行")
		return
	}
	background := false
	var input imageRequest
	defer func() {
		if !background {
			input.cleanup()
			api.inFlight.Unlock()
		}
	}()

	input, err := readImageRequest(w, r)
	if err != nil {
		writeError(w, err.status, err.message)
		return
	}
	if input.count() > 1 && input.ResponseFormat == "png" {
		writeError(w, http.StatusBadRequest, "批量生图需要使用 url 返回格式")
		return
	}
	if api.images == nil && (input.count() > 1 || input.ResponseFormat == "url") {
		writeError(w, http.StatusServiceUnavailable, "未配置图片下载链接")
		return
	}

	if input.count() > 1 {
		job, err := api.startJob(input.count())
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "暂时无法创建生图任务")
			return
		}
		background = true
		go api.runJob(job.ID, input)
		w.Header().Set("Location", "/v1/images/jobs/"+job.ID)
		writeJSON(w, http.StatusAccepted, job)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), generationTimeout)
	defer cancel()
	image, runErr := api.codex.generate(ctx, input.Prompt, input.references)
	if runErr != nil {
		switch ctx.Err() {
		case context.Canceled:
			return
		case context.DeadlineExceeded:
			writeError(w, http.StatusGatewayTimeout, "Codex 生图超时")
		default:
			log.Printf("Codex 生图失败: %v", runErr)
			writeError(w, http.StatusBadGateway, "Codex 未返回有效的 PNG")
		}
		return
	}
	if input.ResponseFormat == "url" {
		uploadCtx, cancel := context.WithTimeout(r.Context(), uploadTimeout)
		defer cancel()
		link, err := api.images.publish(uploadCtx, image)
		if err != nil {
			if errors.Is(uploadCtx.Err(), context.DeadlineExceeded) {
				writeError(w, http.StatusGatewayTimeout, "上传图片超时")
			} else if uploadCtx.Err() == nil {
				log.Printf("上传图片失败: %v", err)
				writeError(w, http.StatusBadGateway, "上传图片失败")
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(link)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(image)
}

func (api *imageAPI) authenticate(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	headers := r.Header.Values("Authorization")
	if len(headers) == 1 && api.authorized(headers[0]) {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeError(w, http.StatusUnauthorized, "需要有效的 Bearer token")
	return false
}

func (api *imageAPI) authorized(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	digest := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(digest[:], api.token[:]) == 1
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
