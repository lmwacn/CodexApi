package imagegen

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"
)

var ErrReferenceScope = errors.New("参考图对象键超出允许的前缀")

const (
	GenerationTimeout = 3 * time.Minute
	StorageTimeout    = 15 * time.Second
	linkLifetime      = 15 * time.Minute
)

type Generator interface {
	Generate(ctx context.Context, req Request, receive func(Image) error) (generated int, err error)
}

type Image struct {
	Data        []byte
	ContentType string
}

type ObjectRef struct {
	Store string
	Key   string
}

type Output struct {
	Ref   ObjectRef
	URL   string
	Bytes int
}

type DownloadLink struct {
	URL       string
	ExpiresAt time.Time
}

type ImageStore interface {
	Put(ctx context.Context, image Image) (ObjectRef, error)
	SignDownload(ctx context.Context, ref ObjectRef, expiresAt time.Time) (DownloadLink, error)
}

type ReferenceReader interface {
	OpenReference(ctx context.Context, key string) (io.ReadCloser, error)
}

type Request struct {
	Prompt     string
	References []string
	Count      int
}

type Service struct {
	generator Generator
	store     ImageStore
	inFlight  sync.Mutex
	jobMu     sync.Mutex
	jobs      map[string]Job
}

func New(generator Generator, store ImageStore) *Service {
	return &Service{generator: generator, store: store, jobs: make(map[string]Job)}
}

func (s *Service) TryAcquire() (release func(), ok bool) {
	if !s.inFlight.TryLock() {
		return nil, false
	}
	return s.inFlight.Unlock, true
}

func (s *Service) CanPublish() bool {
	return s.store != nil
}

func (s *Service) Generate(ctx context.Context, req Request) (Image, int, error) {
	var image Image
	ctx, cancel := context.WithTimeout(ctx, GenerationTimeout)
	defer cancel()
	generated, err := s.generator.Generate(ctx, req, func(result Image) error {
		image = result
		return nil
	})
	if ctx.Err() != nil {
		return Image{}, generated, ctx.Err()
	}
	return image, generated, err
}

func (s *Service) Publish(ctx context.Context, image Image) (DownloadLink, ObjectRef, error) {
	ctx, cancel := context.WithTimeout(ctx, StorageTimeout)
	defer cancel()
	ref, err := s.store.Put(ctx, image)
	if err != nil {
		if ctx.Err() != nil {
			return DownloadLink{}, ref, ctx.Err()
		}
		return DownloadLink{}, ref, err
	}
	link, err := s.store.SignDownload(ctx, ref, time.Now().UTC().Add(linkLifetime))
	if ctx.Err() != nil {
		return DownloadLink{}, ref, ctx.Err()
	}
	return link, ref, err
}
