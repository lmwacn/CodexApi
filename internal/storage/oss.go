package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/lmwacn/CodexApi/internal/imagegen"
)

type OSS struct {
	client *oss.Client
	bucket string
	host   string
}

func NewOSS(client *oss.Client, bucket, downloadHost string) *OSS {
	return &OSS{client: client, bucket: bucket, host: downloadHost}
}

func (s *OSS) Put(ctx context.Context, image imagegen.Image) (imagegen.ObjectRef, error) {
	ref, err := newImageRef("oss")
	if err != nil {
		return imagegen.ObjectRef{}, err
	}
	_, err = s.client.PutObject(ctx, &oss.PutObjectRequest{
		Bucket: oss.Ptr(s.bucket), Key: oss.Ptr(ref.Key), Body: bytes.NewReader(image.Data),
		ContentType: oss.Ptr(image.ContentType), CacheControl: oss.Ptr(privateCacheControl),
	})
	if err != nil {
		return imagegen.ObjectRef{}, fmt.Errorf("OSS PutObject: %w", err)
	}
	return ref, nil
}

func (s *OSS) SignDownload(ctx context.Context, ref imagegen.ObjectRef, expiresAt time.Time) (imagegen.DownloadLink, error) {
	if ref.Store != "oss" {
		return imagegen.DownloadLink{}, errors.New("对象引用不属于 OSS")
	}
	result, err := s.client.Presign(ctx, &oss.GetObjectRequest{
		Bucket: oss.Ptr(s.bucket), Key: oss.Ptr(ref.Key),
	}, oss.PresignExpiration(expiresAt))
	if err != nil {
		// SDK 的错误可能含签名参数，不写入服务日志。
		return imagegen.DownloadLink{}, errors.New("OSS GET URL 签名失败")
	}
	address, err := url.Parse(result.URL)
	if err != nil || address.Host == "" || len(result.SignedHeaders) != 0 {
		return imagegen.DownloadLink{}, errors.New("OSS 签名链接无法直接下载")
	}
	// ESA 回源使用 OSS 域名，客户端通过下载域名传递原始签名参数。
	address.Scheme = "https"
	address.Host = s.host
	return imagegen.DownloadLink{URL: address.String(), ExpiresAt: result.Expiration.UTC()}, nil
}

func (s *OSS) OpenReference(ctx context.Context, key string) (io.ReadCloser, error) {
	result, err := s.client.GetObject(ctx, &oss.GetObjectRequest{
		Bucket: oss.Ptr(s.bucket), Key: oss.Ptr(key),
	})
	if err != nil {
		return nil, fmt.Errorf("OSS GetObject: %w", err)
	}
	return result.Body, nil
}
