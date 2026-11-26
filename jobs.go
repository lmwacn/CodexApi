package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

const maxJobs = 128

type imageJob struct {
	ID        string      `json:"id"`
	Status    string      `json:"status"`
	Total     int         `json:"total"`
	Completed int         `json:"completed"`
	Images    []imageLink `json:"images,omitempty"`
	Error     string      `json:"error,omitempty"`
	expiresAt time.Time
}

func (api *imageAPI) startJob(total int) (imageJob, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return imageJob{}, err
	}
	job := imageJob{ID: hex.EncodeToString(id[:]), Status: "running", Total: total}
	api.jobMu.Lock()
	defer api.jobMu.Unlock()
	api.pruneJobs(time.Now())
	if len(api.jobs) >= maxJobs {
		return imageJob{}, errors.New("任务记录已达上限")
	}
	api.jobs[job.ID] = job
	return job, nil
}

func (api *imageAPI) pruneJobs(now time.Time) {
	for id, job := range api.jobs {
		if !job.expiresAt.IsZero() && !now.Before(job.expiresAt) {
			delete(api.jobs, id)
		}
	}
}

func (api *imageAPI) getJob(w http.ResponseWriter, r *http.Request) {
	if !api.authenticate(w, r) {
		return
	}
	api.jobMu.Lock()
	api.pruneJobs(time.Now())
	job, ok := api.jobs[r.PathValue("id")]
	api.jobMu.Unlock()
	if !ok {
		writeError(w, http.StatusNotFound, "任务不存在或已过期")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (api *imageAPI) runJob(id string, input imageRequest) {
	var failed string
	keys := make([]string, 0, input.count())
	for index := 1; index <= input.count(); index++ {
		prompt := fmt.Sprintf("Create variation %d of %d for this description.\n\n%s", index, input.count(), input.Prompt)
		ctx, cancel := context.WithTimeout(context.Background(), generationTimeout)
		image, err := api.codex.generate(ctx, prompt, input.references)
		cancel()
		if err != nil {
			failed = fmt.Sprintf("第 %d 张图片生成失败", index)
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		ctx, cancel = context.WithTimeout(context.Background(), uploadTimeout)
		key, err := api.images.upload(ctx, image)
		cancel()
		if err != nil {
			failed = fmt.Sprintf("第 %d 张图片上传失败", index)
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		keys = append(keys, key)
		api.jobMu.Lock()
		job := api.jobs[id]
		job.Completed = len(keys)
		api.jobs[id] = job
		api.jobMu.Unlock()
	}

	expiresAt := time.Now().UTC().Add(linkLifetime)
	links := make([]imageLink, 0, len(keys))
	for _, key := range keys {
		link, err := api.images.sign(context.Background(), key, expiresAt)
		if err != nil {
			failed = "生成下载链接失败"
			log.Printf("任务 %s %s: %v", id, failed, err)
			break
		}
		links = append(links, link)
	}
	input.cleanup()
	api.jobMu.Lock()
	defer api.jobMu.Unlock()
	defer api.inFlight.Unlock()
	job := api.jobs[id]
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
	api.jobs[id] = job
}
