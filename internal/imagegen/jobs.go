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
	Generated int
	Images    []DownloadLink
	Outputs   []Output
	Error     string
	owner     string
	expiresAt time.Time
}

func (s *Service) StartJob(ctx context.Context, req Request, owner string, onComplete func(Job), release func()) (Job, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Job{}, err
	}
	job := Job{ID: hex.EncodeToString(id[:]), Status: "running", Total: req.Count, owner: owner}
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.pruneJobs(time.Now())
	if len(s.jobs) >= maxJobs {
		return Job{}, errors.New("任务记录已达上限")
	}
	s.jobs[job.ID] = job
	// 后台任务保留请求上下文中的调用方信息，独立于 HTTP 连接的取消信号。
	go s.runJob(context.WithoutCancel(ctx), job, req, onComplete, release)
	return job, nil
}

func (s *Service) pruneJobs(now time.Time) {
	for id, job := range s.jobs {
		if !job.expiresAt.IsZero() && !now.Before(job.expiresAt) {
			delete(s.jobs, id)
		}
	}
}

func (s *Service) Job(id, owner string) (Job, bool) {
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	s.pruneJobs(time.Now())
	job, ok := s.jobs[id]
	return job, ok && job.owner == owner
}

func (s *Service) runJob(ctx context.Context, job Job, req Request, onComplete func(Job), release func()) {
	var failed string
	outputs := make([]Output, 0, req.Count)
	refs := make([]ObjectRef, 0, req.Count)
	genCtx, stopGeneration := context.WithTimeout(ctx, time.Duration(req.Count)*GenerationTimeout)
	generated, err := s.generator.Generate(genCtx, req, func(image Image) error {
		outputs = append(outputs, Output{Bytes: len(image.Data)})
		if failed != "" {
			return nil
		}
		uploadCtx, cancel := context.WithTimeout(ctx, StorageTimeout)
		ref, err := s.store.Put(uploadCtx, image)
		cancel()
		if err != nil {
			failed = fmt.Sprintf("第 %d 张图片上传失败", len(refs)+1)
			log.Printf("任务 %s %s: %v", job.ID, failed, err)
			// 同一会话的其余文件仍需计入生成张数。
			return nil
		}
		outputs[len(outputs)-1].Ref = ref
		refs = append(refs, ref)
		s.jobMu.Lock()
		progress := s.jobs[job.ID]
		progress.Completed = len(refs)
		s.jobs[job.ID] = progress
		s.jobMu.Unlock()
		return nil
	})
	stopGeneration()
	if err != nil {
		if failed == "" {
			failed = fmt.Sprintf("生成未完成，已取得 %d/%d 张图片", len(refs), req.Count)
		}
		log.Printf("任务 %s %s: %v", job.ID, failed, err)
	}

	expiresAt := time.Now().UTC().Add(linkLifetime)
	signCtx, cancel := context.WithTimeout(ctx, StorageTimeout)
	defer cancel()
	links := make([]DownloadLink, 0, len(refs))
	for i, ref := range refs {
		link, err := s.store.SignDownload(signCtx, ref, expiresAt)
		if err != nil {
			failed = "生成下载链接失败"
			log.Printf("任务 %s %s: %v", job.ID, failed, err)
			break
		}
		outputs[i].URL = link.URL
		links = append(links, link)
	}
	job.Status = "succeeded"
	if len(links) == 0 {
		job.Status = "failed"
	} else if len(links) < job.Total {
		job.Status = "partial"
	} else {
		failed = ""
	}
	job.Completed = len(links)
	job.Generated = generated
	job.Images = links
	job.Outputs = outputs
	job.Error = failed
	job.expiresAt = expiresAt
	onComplete(job)
	s.jobMu.Lock()
	defer s.jobMu.Unlock()
	defer release()
	s.jobs[job.ID] = job
}
