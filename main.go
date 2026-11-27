package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/lmwacn/CodexApi/internal/codex"
	"github.com/lmwacn/CodexApi/internal/httpapi"
	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/lmwacn/CodexApi/internal/storage"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP 监听地址")
	flag.Parse()

	token := os.Getenv("CODEX_API_TOKEN")
	if token == "" || len(strings.Fields(token)) != 1 || strings.TrimSpace(token) != token {
		log.Fatal("请设置非空且不含空白的 CODEX_API_TOKEN")
	}
	generator, err := codex.Find()
	if err != nil {
		log.Fatal(err)
	}
	store, references, err := storage.Configure()
	if err != nil {
		log.Fatal(err)
	}

	const requestTimeout = time.Minute
	server := &http.Server{
		Addr:              *addr,
		Handler:           httpapi.New(token, imagegen.New(generator, store), references),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       requestTimeout,
		WriteTimeout:      requestTimeout + imagegen.GenerationTimeout + imagegen.StorageTimeout + 15*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Printf("Codex 生图服务监听 %s", *addr)
	log.Fatal(server.ListenAndServe())
}
