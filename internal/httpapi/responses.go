package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/lmwacn/CodexApi/internal/imagegen"
)

type downloadLinkResponse struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

type jobResponse struct {
	ID        string                 `json:"id"`
	Status    string                 `json:"status"`
	Total     int                    `json:"total"`
	Completed int                    `json:"completed"`
	Images    []downloadLinkResponse `json:"images,omitempty"`
	Error     string                 `json:"error,omitempty"`
}

type responseFormat string

const (
	pngFormat  responseFormat = "png"
	linkFormat responseFormat = "url"
)

func resolveFormat(value string, count int) (responseFormat, *inputError) {
	switch responseFormat(value) {
	case "":
		if count > 1 {
			return linkFormat, nil
		}
		return pngFormat, nil
	case pngFormat:
		if count > 1 {
			return "", badInput("批量生图需要使用 url 返回格式")
		}
		return pngFormat, nil
	case linkFormat:
		return linkFormat, nil
	default:
		return "", badInput("response_format 需要是 png 或 url")
	}
}

func writeImage(w http.ResponseWriter, image imagegen.Image) error {
	w.Header().Set("Content-Type", image.ContentType)
	_, err := w.Write(image.Data)
	return err
}

func writeDownloadLink(w http.ResponseWriter, link imagegen.DownloadLink) {
	writeJSON(w, http.StatusOK, downloadLinkResponse(link))
}

func writeAcceptedJob(w http.ResponseWriter, job imagegen.Job) {
	w.Header().Set("Location", "/v1/images/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, formatJob(job))
}

func writeJob(w http.ResponseWriter, job imagegen.Job) {
	writeJSON(w, http.StatusOK, formatJob(job))
}

func formatJob(job imagegen.Job) jobResponse {
	var images []downloadLinkResponse
	for _, link := range job.Images {
		images = append(images, downloadLinkResponse(link))
	}
	return jobResponse{
		ID: job.ID, Status: job.Status, Total: job.Total, Completed: job.Completed,
		Images: images, Error: job.Error,
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
