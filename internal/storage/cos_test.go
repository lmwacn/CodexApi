package storage

import (
	"bytes"
	"context"
	"errors"
	"hash/crc64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/tencentyun/cos-go-sdk-v5"
)

func TestCOSUploadReadAndDownload(t *testing.T) {
	const secretID = "test-cos-id"
	image := []byte("test-image-data")
	var mu sync.Mutex
	objects := map[string][]byte{"/references/配色.png": image}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		signature := r.Header.Get("Authorization")
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/generated/") {
			signature = r.URL.Query().Encode()
		}
		if !strings.Contains(signature, "q-ak="+secretID) || !strings.Contains(signature, "q-signature=") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodPut:
			data, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(data, image) || r.Header.Get("Content-Type") != "image/png" ||
				r.Header.Get("Cache-Control") != privateCacheControl {
				t.Errorf("invalid upload: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[r.URL.Path] = data
			sum := crc64.Checksum(data, crc64.MakeTable(crc64.ECMA))
			w.Header().Set("x-cos-hash-crc64ecma", strconv.FormatUint(sum, 10))
		case http.MethodGet:
			data, ok := objects[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	address, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: address}, &http.Client{
		Transport: &cos.AuthorizationTransport{
			SecretID: secretID, SecretKey: "test-cos-secret", Transport: server.Client().Transport,
		},
	})
	store := NewCOS(client)
	reader := scopedReferences{reader: store, prefix: "references/"}
	ctx := context.Background()

	for _, key := range []string{"references/../generated/a.png", "https://example.com/a.png", "references-bak/a.png", "references/"} {
		if _, err := reader.OpenReference(ctx, key); !errors.Is(err, imagegen.ErrReferenceScope) {
			t.Fatalf("out-of-scope key %q returned %v", key, err)
		}
	}
	body, err := reader.OpenReference(ctx, "references/配色.png")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(body)
	body.Close()
	if err != nil || !bytes.Equal(data, image) {
		t.Fatalf("read reference: %q %v", data, err)
	}

	ref, err := store.Put(ctx, imagegen.Image{Data: image, ContentType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	link, err := store.SignDownload(ctx, ref, expiry)
	if err != nil || ref.Store != "cos" || !link.ExpiresAt.Equal(expiry) {
		t.Fatalf("sign download: %v", err)
	}
	signed, err := server.Client().Get(link.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer signed.Body.Close()
	data, err = io.ReadAll(signed.Body)
	if err != nil || signed.StatusCode != http.StatusOK || !bytes.Equal(data, image) {
		t.Fatalf("signed download: %d %q %v", signed.StatusCode, data, err)
	}
}
