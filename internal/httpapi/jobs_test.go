package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"github.com/lmwacn/CodexApi/internal/codex"
	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/lmwacn/CodexApi/internal/storage"
	"github.com/lmwacn/CodexApi/internal/usage"
)

func TestBatchWithReferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEST_IMAGE_DIR", dir)
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.Mkdir(filepath.Join(dir, "generated_images"), 0700); err != nil {
		t.Fatal(err)
	}
	var pngImage bytes.Buffer
	if err := png.Encode(&pngImage, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.png"), pngImage.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	var jpegImage bytes.Buffer
	if err := jpeg.Encode(&jpegImage, image.NewGray(image.Rect(0, 0, 16, 16)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.jpeg"), jpegImage.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "codex")
	script := `#!/bin/sh
set -eu
refs=0
while [ "$#" -gt 0 ]; do
    if [ "$1" = -i ]; then
        shift
        refs=$((refs + 1))
        case "$refs" in
          1) test "${1##*/}" = "reference-1.png"; cmp "$1" "$TEST_IMAGE_DIR/fixture.png" ;;
          2) test "${1##*/}" = "reference-2.jpeg"; cmp "$1" "$TEST_IMAGE_DIR/fixture.jpeg" ;;
          *) exit 1 ;;
        esac
    fi
    shift
done
test "$refs" -eq 2
prompt=$(cat)
case "$prompt" in
  *"Generate exactly 2 independent PNG files"*) requested=2 ;;
  *"Generate exactly one image"*) requested=1 ;;
  *) exit 1 ;;
esac
printf '%s\n' "$requested" >> "$TEST_IMAGE_DIR/invocations"
thread=01a218e7-1804-76c2-8f5b-995cf0b8e296
printf '{"type":"thread.started","thread_id":"%s"}\n' "$thread"
mkdir "$TEST_IMAGE_DIR/generated_images/$thread"
count=$requested
case "$prompt" in *"fixture for missing output"*) count=1 ;; esac
i=1
while [ "$i" -le "$count" ]; do
    cp "$TEST_IMAGE_DIR/fixture.png" "$TEST_IMAGE_DIR/generated_images/$thread/result-$i.png"
    i=$((i + 1))
done
if [ "$count" -lt "$requested" ]; then exit 1; fi
printf '{"type":"turn.completed"}\n'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	var uploads atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/test-bucket/references/colors.png":
				_, _ = w.Write(pngImage.Bytes())
			case "/test-bucket/references/layout.jpg":
				_, _ = w.Write(jpegImage.Bytes())
			default:
				http.NotFound(w, r)
			}
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(data, pngImage.Bytes()) || r.Method != http.MethodPut {
			t.Errorf("unexpected OSS request: %s %s (%v)", r.Method, r.URL.Path, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if uploads.Add(1) == 4 {
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer origin.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("us-west-1").
		WithEndpoint(origin.URL).WithUsePathStyle(true).WithDisableUploadCRC64Check(true).
		WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test-id", "test-secret")))
	generator, err := codex.Find()
	if err != nil {
		t.Fatal(err)
	}
	store := storage.NewOSS(client, "test-bucket", "images.example.com")
	keyFile := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(keyFile, []byte(`{"client-a":"test-token","client-b":"other-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	keys, err := LoadKeys("", keyFile)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "usage.db")
	audit, err := usage.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer audit.Close()
	proxies, err := TrustedProxies("127.0.0.1/32,198.51.100.0/24")
	if err != nil {
		t.Fatal(err)
	}
	service := imagegen.New(generator, store)
	mux := New(keys, service, store, Options{Audit: audit, TrustedProxies: proxies})

	for _, want := range []struct {
		prompt string
		status string
		count  int
		made   int
		err    string
	}{
		{"Combine the attached references.", "succeeded", 2, 2, ""},
		{"Combine the attached references.", "partial", 1, 2, "第 2 张图片上传失败"},
		{"fixture for missing output", "partial", 1, 1, "生成未完成，已取得 1/2 张图片"},
	} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("prompt", want.prompt); err != nil {
			t.Fatal(err)
		}
		if err := form.WriteField("n", "2"); err != nil {
			t.Fatal(err)
		}
		for _, reference := range []struct {
			name string
			data []byte
		}{{"a.png", pngImage.Bytes()}, {"b.jpg", jpegImage.Bytes()}} {
			file, err := form.CreateFormFile("reference_images", reference.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.Write(reference.data); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		post := httptest.NewRequest(http.MethodPost, "/v1/images/generations", &body)
		post.Header.Set("Content-Type", form.FormDataContentType())
		post.Header.Set("Authorization", "Bearer test-token")
		post.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.1")
		post.Header.Set("User-Agent", "test-client")
		post.RemoteAddr = "127.0.0.1:1234"
		submitted := httptest.NewRecorder()
		mux.ServeHTTP(submitted, post)
		if submitted.Code != http.StatusAccepted {
			t.Fatalf("submit: %d %s", submitted.Code, submitted.Body)
		}
		location := submitted.Header().Get("Location")
		requestID := submitted.Header().Get("X-Request-ID")
		if requestID == "" {
			t.Fatal("missing request ID")
		}
		unauthorized := httptest.NewRecorder()
		mux.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, location, nil))
		if unauthorized.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated poll: %d", unauthorized.Code)
		}
		crossKey := httptest.NewRequest(http.MethodGet, location, nil)
		crossKey.Header.Set("Authorization", "Bearer other-token")
		forbidden := httptest.NewRecorder()
		mux.ServeHTTP(forbidden, crossKey)
		if forbidden.Code != http.StatusNotFound {
			t.Fatalf("cross-key poll: %d", forbidden.Code)
		}

		deadline := time.Now().Add(5 * time.Second)
		for {
			poll := httptest.NewRequest(http.MethodGet, location, nil)
			poll.Header.Set("Authorization", "Bearer test-token")
			result := httptest.NewRecorder()
			mux.ServeHTTP(result, poll)
			var job jobResponse
			if err := json.Unmarshal(result.Body.Bytes(), &job); err != nil || result.Code != http.StatusOK {
				t.Fatalf("poll: %d %s (%v)", result.Code, result.Body, err)
			}
			if job.Status != "running" {
				if job.Status != want.status || job.Completed != want.count || len(job.Images) != want.count || job.Error != want.err {
					t.Fatalf("unexpected job: %+v", job)
				}
				for _, link := range job.Images {
					if !strings.HasPrefix(link.URL, "https://images.example.com/") || !strings.Contains(link.URL, "x-oss-signature=") {
						t.Fatal("missing signed download URL")
					}
				}
				checkBatchAudit(t, dbPath, requestID, job, want.prompt, want.made)
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("job did not finish")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	post := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(
		`{"prompt":"Combine the two references","reference_objects":["references/colors.png","references/layout.jpg"]}`))
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("Authorization", "Bearer test-token")
	post.RemoteAddr = "192.0.2.8:1234"
	post.Header.Set("X-Forwarded-For", "203.0.113.99")
	received := httptest.NewRecorder()
	mux.ServeHTTP(received, post)
	if received.Code != http.StatusOK || received.Header().Get("Content-Type") != "image/png" ||
		!bytes.Equal(received.Body.Bytes(), pngImage.Bytes()) {
		t.Fatalf("object references and direct PNG: %d %s", received.Code, received.Body)
	}
	calls, err := os.ReadFile(filepath.Join(dir, "invocations"))
	if err != nil || string(calls) != "2\n2\n2\n1\n" {
		t.Fatalf("expected one Codex invocation per request: %q (%v)", calls, err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var clientIP string
	var images string
	err = db.QueryRow("SELECT client_ip, images_json FROM generation_requests WHERE id = ?", received.Header().Get("X-Request-ID")).Scan(&clientIP, &images)
	if err != nil || clientIP != "192.0.2.8" || strings.Contains(images, "url") {
		t.Fatalf("direct PNG audit: %s %s %v", clientIP, images, err)
	}

	release, acquired := service.TryAcquire()
	if !acquired {
		t.Fatal("service unexpectedly busy")
	}
	busy := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	busy.Header.Set("Authorization", "Bearer other-token")
	rejected := httptest.NewRecorder()
	mux.ServeHTTP(rejected, busy)
	release()
	var key, status string
	var resultCode int
	err = db.QueryRow("SELECT key_id, status, http_status FROM generation_requests WHERE id = ?",
		rejected.Header().Get("X-Request-ID")).Scan(&key, &status, &resultCode)
	if err != nil || rejected.Code != http.StatusTooManyRequests || key != "client-b" || status != "rejected" || resultCode != 429 {
		t.Fatalf("busy request audit: %d %s %s %d %v", rejected.Code, key, status, resultCode, err)
	}
}

func checkBatchAudit(t *testing.T, path, id string, job jobResponse, prompt string, made int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var key, ip, peer, agent, storedPrompt, jobID, status, images string
	var requested, references, generated, delivered, httpStatus int
	err = db.QueryRow(`SELECT key_id, client_ip, peer_ip, user_agent, prompt, job_id, status,
		requested_count, reference_count, generated_count, delivered_count, http_status, images_json
		FROM generation_requests WHERE id = ?`, id).
		Scan(&key, &ip, &peer, &agent, &storedPrompt, &jobID, &status,
			&requested, &references, &generated, &delivered, &httpStatus, &images)
	if err != nil {
		t.Fatal(err)
	}
	if key != "client-a" || ip != "203.0.113.9" || peer != "127.0.0.1" || agent != "test-client" ||
		storedPrompt != prompt || jobID != job.ID || status != job.Status || requested != 2 || references != 2 ||
		generated != made || delivered != job.Completed || httpStatus != 202 {
		t.Fatal("recorded request or counts do not match")
	}
	var outputs []usage.Image
	if err := json.Unmarshal([]byte(images), &outputs); err != nil || len(outputs) != made {
		t.Fatalf("unexpected recorded images: %s, %v", images, err)
	}
	for i, out := range outputs {
		if out.Bytes <= 0 || strings.Contains(out.URL, "?") {
			t.Fatalf("unexpected image metadata: %+v", out)
		}
		if i < delivered && (out.Store != "oss" || !strings.HasPrefix(out.Key, "generated/") ||
			!strings.HasPrefix(job.Images[i].URL, out.URL+"?")) {
			t.Fatalf("missing persisted image address: %+v", out)
		}
	}
}
