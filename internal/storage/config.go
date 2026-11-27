package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/tencentyun/cos-go-sdk-v5"
)

const privateCacheControl = "private, no-store"

func Configure() (imagegen.ImageStore, imagegen.ReferenceReader, error) {
	var store imagegen.ImageStore
	var err error
	switch provider := os.Getenv("CODEX_STORAGE_PROVIDER"); provider {
	case "", "oss":
		store, err = configureOSS(provider == "oss")
	case "cos":
		store, err = configureCOS()
	default:
		return nil, nil, fmt.Errorf("未知的 CODEX_STORAGE_PROVIDER %q", provider)
	}
	if err != nil {
		return nil, nil, err
	}
	prefix := os.Getenv("CODEX_REFERENCE_PREFIX")
	if prefix == "" {
		return store, nil, nil
	}
	reader, ok := store.(imagegen.ReferenceReader)
	if !ok || !strings.HasSuffix(prefix, "/") || !canonicalKey(strings.TrimSuffix(prefix, "/")) {
		return nil, nil, errors.New("CODEX_REFERENCE_PREFIX 需要支持参考图读取的存储和以 / 结尾的对象前缀")
	}
	return store, scopedReferences{reader: reader, prefix: prefix}, nil
}

func configureOSS(required bool) (imagegen.ImageStore, error) {
	bucket := os.Getenv("CODEX_OSS_BUCKET")
	region := os.Getenv("CODEX_OSS_REGION")
	host := os.Getenv("CODEX_OSS_DOWNLOAD_HOST")
	keyID := os.Getenv("OSS_ACCESS_KEY_ID")
	secret := os.Getenv("OSS_ACCESS_KEY_SECRET")
	if !required && bucket == "" && region == "" && host == "" && keyID == "" && secret == "" {
		return nil, nil
	}
	if bucket == "" || region == "" || host == "" || keyID == "" || secret == "" {
		return nil, errors.New("需要完整配置 OSS 桶、地域、下载域名和访问密钥")
	}
	if strings.ContainsAny(host, "/:@?#% \t\r\n") {
		return nil, errors.New("CODEX_OSS_DOWNLOAD_HOST 需要是域名")
	}
	cfg := oss.LoadDefaultConfig().
		WithRegion(region).
		WithRetryMaxAttempts(2).
		WithCredentialsProvider(credentials.NewStaticCredentialsProvider(keyID, secret))
	return NewOSS(oss.NewClient(cfg), bucket, host), nil
}

func configureCOS() (imagegen.ImageStore, error) {
	address, err := url.Parse(os.Getenv("CODEX_COS_BUCKET_URL"))
	if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.User != nil ||
		address.RawQuery != "" || address.ForceQuery || address.Fragment != "" || (address.Path != "" && address.Path != "/") {
		return nil, errors.New("CODEX_COS_BUCKET_URL 需要是 HTTPS 桶地址")
	}
	id := os.Getenv("COS_SECRET_ID")
	secret := os.Getenv("COS_SECRET_KEY")
	if id == "" || secret == "" {
		return nil, errors.New("需要配置 COS_SECRET_ID 和 COS_SECRET_KEY")
	}
	client := cos.NewClient(&cos.BaseURL{BucketURL: address}, &http.Client{
		Transport: &cos.AuthorizationTransport{
			SecretID: id, SecretKey: secret, SessionToken: os.Getenv("COS_SESSION_TOKEN"),
		},
	})
	return NewCOS(client), nil
}

func newImageRef(store string) (imagegen.ObjectRef, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return imagegen.ObjectRef{}, err
	}
	return imagegen.ObjectRef{Store: store, Key: "generated/" + hex.EncodeToString(id[:]) + ".png"}, nil
}

type scopedReferences struct {
	reader imagegen.ReferenceReader
	prefix string
}

func (s scopedReferences) OpenReference(ctx context.Context, key string) (io.ReadCloser, error) {
	if !canonicalKey(key) || !strings.HasPrefix(key, s.prefix) {
		return nil, imagegen.ErrReferenceScope
	}
	return s.reader.OpenReference(ctx, key)
}

func canonicalKey(key string) bool {
	return key != "." && key != ".." && !strings.HasPrefix(key, "../") &&
		!strings.ContainsAny(key, ":\\\x00\r\n") && !strings.HasPrefix(key, "/") && path.Clean(key) == key
}
