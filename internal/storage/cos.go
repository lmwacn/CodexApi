package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/lmwacn/CodexApi/internal/imagegen"
	"github.com/tencentyun/cos-go-sdk-v5"
)

type COS struct {
	client *cos.Client
}

func NewCOS(client *cos.Client) *COS {
	return &COS{client: client}
}

func (s *COS) Put(ctx context.Context, image imagegen.Image) (imagegen.ObjectRef, error) {
	ref, err := newImageRef("cos")
	if err != nil {
		return imagegen.ObjectRef{}, err
	}
	_, err = s.client.Object.Put(ctx, ref.Key, bytes.NewReader(image.Data), &cos.ObjectPutOptions{
		ObjectPutHeaderOptions: &cos.ObjectPutHeaderOptions{
			ContentType: image.ContentType, CacheControl: privateCacheControl,
		},
	})
	if err != nil {
		return imagegen.ObjectRef{}, fmt.Errorf("COS PutObject: %w", err)
	}
	return ref, nil
}

func (s *COS) SignDownload(ctx context.Context, ref imagegen.ObjectRef, expiresAt time.Time) (imagegen.DownloadLink, error) {
	if ref.Store != "cos" {
		return imagegen.DownloadLink{}, errors.New("对象引用不属于 COS")
	}
	if time.Until(expiresAt) <= 0 {
		return imagegen.DownloadLink{}, errors.New("COS 下载链接有效期已结束")
	}
	address, err := s.client.Object.GetPresignedURL2(ctx, http.MethodGet, ref.Key, time.Until(expiresAt), nil)
	if err != nil {
		return imagegen.DownloadLink{}, errors.New("COS GET URL 签名失败")
	}
	return imagegen.DownloadLink{URL: address.String(), ExpiresAt: expiresAt.UTC()}, nil
}

func (s *COS) OpenReference(ctx context.Context, key string) (io.ReadCloser, error) {
	result, err := s.client.Object.Get(ctx, key, nil)
	if err != nil {
		return nil, fmt.Errorf("COS GetObject: %w", err)
	}
	return result.Body, nil
}
