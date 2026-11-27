package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/lmwacn/CodexApi/internal/codex"
	"github.com/lmwacn/CodexApi/internal/httpapi"
	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/lmwacn/CodexApi/internal/storage"
	"github.com/lmwacn/CodexApi/internal/usage"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "HTTP 监听地址")
	flag.Parse()

	keys, err := httpapi.LoadKeys(os.Getenv("CODEX_API_TOKEN"), os.Getenv("CODEX_API_KEYS_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	admin, err := httpapi.AdminTokenHash(keys, os.Getenv("CODEX_ADMIN_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	trusted, err := httpapi.TrustedProxies(os.Getenv("CODEX_TRUSTED_PROXY_CIDRS"))
	if err != nil {
		log.Fatal(err)
	}
	generator, err := codex.Find()
	if err != nil {
		log.Fatal(err)
	}
	store, references, err := storage.Configure()
	if err != nil {
		log.Fatal(err)
	}
	database := os.Getenv("CODEX_USAGE_DB_PATH")
	if database == "" {
		database = "codexapi-usage.db"
	}
	audit, err := usage.Open(database)
	if err != nil {
		log.Fatalf("打开用量数据库失败: %v", err)
	}
	defer audit.Close()

	const requestTimeout = time.Minute
	server := &http.Server{
		Addr: *addr,
		Handler: httpapi.New(keys, imagegen.New(generator, store), references,
			httpapi.Options{Audit: audit, TrustedProxies: trusted, AdminTokenHash: admin}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       requestTimeout,
		WriteTimeout:      requestTimeout + imagegen.GenerationTimeout + imagegen.StorageTimeout + 15*time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	log.Printf("Codex 生图服务监听 %s", *addr)
	log.Fatal(server.ListenAndServe())
}
