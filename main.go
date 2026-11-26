package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	tokenEnv          = "CODEX_API_TOKEN"
	generationTimeout = 3 * time.Minute
	maxBodyBytes      = 16 << 10
)

type imageAPI struct {
	token    [sha256.Size]byte
	codex    codexCLI
	images   *imageStore
	inFlight sync.Mutex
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
	api := &imageAPI{token: sha256.Sum256([]byte(token)), codex: codex, images: images}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", api.generate)
	server := &http.Server{
		Addr:              *addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      generationTimeout + uploadTimeout + 15*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Printf("Codex 生图服务监听 %s", *addr)
	log.Fatal(server.ListenAndServe())
}

func (api *imageAPI) generate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 || !api.authorized(headers[0]) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "需要有效的 Bearer token")
		return
	}

	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "请求需要使用 application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var input struct {
		Prompt         string `json:"prompt"`
		ResponseFormat string `json:"response_format"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&input)
	if err == nil {
		var extra json.RawMessage
		err = decoder.Decode(&extra)
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("请求包含多个 JSON 值")
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体超过 16 KiB")
		return
	}
	prompt := strings.TrimSpace(input.Prompt)
	if err != nil || prompt == "" {
		writeError(w, http.StatusBadRequest, "请求需要包含非空的 prompt 字符串")
		return
	}
	switch input.ResponseFormat {
	case "", "png":
	case "url":
		if api.images == nil {
			writeError(w, http.StatusServiceUnavailable, "未配置图片下载链接")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "response_format 需要是 png 或 url")
		return
	}

	if !api.inFlight.TryLock() {
		writeError(w, http.StatusTooManyRequests, "已有生图任务正在运行")
		return
	}
	defer api.inFlight.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), generationTimeout)
	defer cancel()
	image, err := api.codex.generate(ctx, prompt)
	if err != nil {
		switch ctx.Err() {
		case context.Canceled:
			return
		case context.DeadlineExceeded:
			writeError(w, http.StatusGatewayTimeout, "Codex 生图超时")
		default:
			log.Printf("Codex 生图失败: %v", err)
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

func (api *imageAPI) authorized(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	digest := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(digest[:], api.token[:]) == 1
}

func writeError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
