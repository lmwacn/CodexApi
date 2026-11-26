package main

import (
	"bytes"
	"crypto/sha256"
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
)

func TestBatchWithReferences(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEST_IMAGE_DIR", dir)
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
cat > /dev/null
thread=01a218e7-1804-76c2-8f5b-995cf0b8e296
printf '{"type":"thread.started","thread_id":"%s"}\n' "$thread"
mkdir "$TEST_IMAGE_DIR/$thread"
cp "$TEST_IMAGE_DIR/fixture.png" "$TEST_IMAGE_DIR/$thread/result.png"
printf '{"type":"turn.completed"}\n'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	var uploads atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	api := &imageAPI{
		token:  sha256.Sum256([]byte("test-token")),
		codex:  codexCLI{binary: binary, imageRoot: dir},
		images: &imageStore{client: client, bucket: "test-bucket", host: "images.example.com"},
		jobs:   make(map[string]imageJob),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", api.generate)
	mux.HandleFunc("GET /v1/images/jobs/{id}", api.getJob)

	for _, want := range []struct {
		status string
		count  int
	}{{"succeeded", 2}, {"partial", 1}} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("prompt", "Combine the attached references."); err != nil {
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
		submitted := httptest.NewRecorder()
		mux.ServeHTTP(submitted, post)
		if submitted.Code != http.StatusAccepted {
			t.Fatalf("submit: %d %s", submitted.Code, submitted.Body)
		}
		location := submitted.Header().Get("Location")
		unauthorized := httptest.NewRecorder()
		mux.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, location, nil))
		if unauthorized.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated poll: %d", unauthorized.Code)
		}

		deadline := time.Now().Add(5 * time.Second)
		for {
			poll := httptest.NewRequest(http.MethodGet, location, nil)
			poll.Header.Set("Authorization", "Bearer test-token")
			result := httptest.NewRecorder()
			mux.ServeHTTP(result, poll)
			var job imageJob
			if err := json.Unmarshal(result.Body.Bytes(), &job); err != nil || result.Code != http.StatusOK {
				t.Fatalf("poll: %d %s (%v)", result.Code, result.Body, err)
			}
			if job.Status != "running" {
				if job.Status != want.status || job.Completed != want.count || len(job.Images) != want.count {
					t.Fatalf("unexpected job: %+v", job)
				}
				for _, link := range job.Images {
					if !strings.HasPrefix(link.URL, "https://images.example.com/") || !strings.Contains(link.URL, "x-oss-signature=") {
						t.Fatal("missing signed download URL")
					}
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("job did not finish")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
