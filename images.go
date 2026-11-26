package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

const (
	uploadTimeout = 15 * time.Second
	linkLifetime  = 15 * time.Minute
)

type imageLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type imageStore struct {
	client *oss.Client
	bucket string
	host   string
}

func configureImageStore() (*imageStore, error) {
	bucket := os.Getenv("CODEX_OSS_BUCKET")
	region := os.Getenv("CODEX_OSS_REGION")
	host := os.Getenv("CODEX_OSS_DOWNLOAD_HOST")
	keyID := os.Getenv("OSS_ACCESS_KEY_ID")
	secret := os.Getenv("OSS_ACCESS_KEY_SECRET")
	if bucket == "" && region == "" && host == "" && keyID == "" && secret == "" {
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
	return &imageStore{client: oss.NewClient(cfg), bucket: bucket, host: host}, nil
}

func (s *imageStore) publish(ctx context.Context, image []byte) (imageLink, error) {
	key, err := s.upload(ctx, image)
	if err != nil {
		return imageLink{}, err
	}
	return s.sign(ctx, key, time.Now().UTC().Add(linkLifetime))
}

func (s *imageStore) upload(ctx context.Context, image []byte) (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	key := "generated/" + hex.EncodeToString(id[:]) + ".png"

	_, err := s.client.PutObject(ctx, &oss.PutObjectRequest{
		Bucket: oss.Ptr(s.bucket), Key: oss.Ptr(key), Body: bytes.NewReader(image),
		ContentType: oss.Ptr("image/png"), CacheControl: oss.Ptr("private, no-store"),
	})
	if err != nil {
		return "", fmt.Errorf("OSS PutObject: %w", err)
	}
	return key, nil
}

func (s *imageStore) sign(ctx context.Context, key string, expiresAt time.Time) (imageLink, error) {
	result, err := s.client.Presign(ctx, &oss.GetObjectRequest{
		Bucket: oss.Ptr(s.bucket), Key: oss.Ptr(key),
	}, oss.PresignExpiration(expiresAt))
	if err != nil {
		// SDK 的错误可能含签名参数，不写入服务日志。
		return imageLink{}, errors.New("OSS GET URL 签名失败")
	}
	address, err := url.Parse(result.URL)
	if err != nil || address.Host == "" || len(result.SignedHeaders) != 0 {
		return imageLink{}, errors.New("OSS 签名链接无法直接下载")
	}
	// ESA 回源使用 OSS 域名，客户端通过下载域名传递原始签名参数。
	address.Scheme = "https"
	address.Host = s.host
	return imageLink{URL: address.String(), ExpiresAt: result.Expiration.UTC()}, nil
}
