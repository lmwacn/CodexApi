package imagegen

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"time"
)

const maxJobs = 128

type Job struct {
	ID        string
	Status    string
	Total     int
	Completed int
	Images    []DownloadLink
	Error     string
	expiresAt time.Time
}

func (s *Service) StartJob(ctx context.Context, req Request, release func()) (Job, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Job{}, err
	}
	job := Job{ID: hex.EncodeToString(id[:]), Status: "running", Total: req.Count}
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.pruneJobs(time.Now())
	if len(s.jobs) >= maxJobs {
		return Job{}, errors.New("任务记录已达上限")
	}
	s.jobs[job.ID] = job
	// 后台任务保留请求上下文中的调用方信息，独立于 HTTP 连接的取消信号。
	go s.runJob(context.WithoutCancel(ctx), job.ID, req, release)
	return job, nil
}

func (s *Service) pruneJobs(now time.Time) {
	for id, job := range s.jobs {
		if !job.expiresAt.IsZero() && !now.Before(job.expiresAt) {
			delete(s.jobs, id)
		}
	}
}

func (s *Service) Job(id string) (Job, bool) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.pruneJobs(time.Now())
	job, ok := s.jobs[id]
	return job, ok
}

func (s *Service) runJob(ctx context.Context, id string, req Request, release func()) {
	var failed string
	refs := make([]ObjectRef, 0, req.Count)
	for index := 1; index <= req.Count; index++ {
		variation := req
		variation.Prompt = fmt.Sprintf("Create variation %d of %d for this description.\n\n%s", index, req.Count, req.Prompt)
		image, err := s.Generate(ctx, variation)
		if err != nil {
			failed = fmt.Sprintf("第 %d 张图片生成失败", index)
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		uploadCtx, cancel := context.WithTimeout(ctx, StorageTimeout)
		ref, err := s.store.Put(uploadCtx, image)
		cancel()
		if err != nil {
			failed = fmt.Sprintf("第 %d 张图片上传失败", index)
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		refs = append(refs, ref)
		s.jobMu.Lock()
		job := s.jobs[id]
		job.Completed = len(refs)
		s.jobs[id] = job
		s.jobMu.Unlock()
	}

	expiresAt := time.Now().UTC().Add(linkLifetime)
	signCtx, cancel := context.WithTimeout(ctx, StorageTimeout)
	defer cancel()
	links := make([]DownloadLink, 0, len(refs))
	for _, ref := range refs {
		link, err := s.store.SignDownload(signCtx, ref, expiresAt)
		if err != nil {
			failed = "生成下载链接失败"
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		links = append(links, link)
	}
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	defer release()
	job := s.jobs[id]
	job.Status = "succeeded"
	if len(links) == 0 {
		job.Status = "failed"
	} else if len(links) < job.Total {
		job.Status = "partial"
	}
	job.Completed = len(links)
	job.Images = links
	job.Error = failed
	job.expiresAt = expiresAt
	s.jobs[id] = job
}
