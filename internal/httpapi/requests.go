package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lmwacn/CodexApi/internal/imagegen"
)

const (
	maxOutputs        = 4
	maxReferences     = 5
	maxReferenceBytes = 6 << 20
	maxMultipartBytes = maxReferences*maxReferenceBytes + (64 << 10)
	maxBodyBytes      = 16 << 10
)

type imageRequest struct {
	Prompt         string   `json:"prompt"`
	ResponseFormat string   `json:"response_format"`
	N              *int     `json:"n"`
	ReferenceKeys  []string `json:"reference_objects"`
	dir            string
	references     []string
}

func (input imageRequest) count() int {
	if input.N == nil {
		return 1
	}
	return *input.N
}

func (input imageRequest) cleanup() {
	if input.dir != "" {
		if err := os.RemoveAll(input.dir); err != nil {
			log.Printf("清理参考图失败: %v", err)
		}
	}
}

type inputError struct {
	status  int
	message string
}

func badInput(message string) *inputError {
	return &inputError{http.StatusBadRequest, message}
}

func bodyError(err error, limitMessage, message string) *inputError {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return &inputError{http.StatusRequestEntityTooLarge, limitMessage}
	}
	return badInput(message)
}

func readImageRequest(w http.ResponseWriter, r *http.Request) (imageRequest, *inputError) {
	var input imageRequest
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json":
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			return input, bodyError(err, "JSON 请求体超过 16 KiB", "请求 JSON 无效")
		}
		if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
			return input, bodyError(err, "JSON 请求体超过 16 KiB", "请求需要包含单个 JSON 对象")
		}
	case "multipart/form-data":
		r.Body = http.MaxBytesReader(w, r.Body, maxMultipartBytes)
		if err := input.readMultipart(r); err != nil {
			return input, err
		}
	default:
		return input, &inputError{http.StatusUnsupportedMediaType, "请求需要使用 application/json 或 multipart/form-data"}
	}
	input.Prompt = strings.TrimSpace(input.Prompt)
	if input.Prompt == "" {
		return input, badInput("请求需要包含非空的 prompt 字符串")
	}
	if input.count() < 1 || input.count() > maxOutputs {
		return input, badInput("n 需要是 1 到 4 的整数")
	}
	if len(input.ReferenceKeys) > maxReferences {
		return input, badInput(fmt.Sprintf("reference_objects 最多包含 %d 个对象键", maxReferences))
	}
	return input, nil
}

func (input *imageRequest) loadObjects(ctx context.Context, reader imagegen.ReferenceReader) *inputError {
	if len(input.ReferenceKeys) == 0 {
		return nil
	}
	if reader == nil {
		return &inputError{http.StatusServiceUnavailable, "未配置对象存储参考图"}
	}
	ctx, cancel := context.WithTimeout(ctx, imagegen.StorageTimeout)
	defer cancel()
	for _, key := range input.ReferenceKeys {
		body, err := reader.OpenReference(ctx, key)
		if errors.Is(err, imagegen.ErrReferenceScope) {
			return badInput(err.Error())
		}
		if err != nil {
			return referenceReadError(ctx)
		}
		saveErr := input.saveReference(body, func(error) *inputError { return referenceReadError(ctx) })
		body.Close()
		if ctx.Err() != nil {
			return referenceReadError(ctx)
		}
		if saveErr != nil {
			return saveErr
		}
	}
	return nil
}

func referenceReadError(ctx context.Context) *inputError {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &inputError{http.StatusGatewayTimeout, "读取参考图超时"}
	}
	return &inputError{http.StatusBadGateway, "无法读取参考图对象"}
}

func (input *imageRequest) readMultipart(r *http.Request) *inputError {
	reader, err := r.MultipartReader()
	if err != nil {
		return badInput("multipart 请求无效")
	}
	fields := make(map[string]bool, 3)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return bodyError(err, "multipart 请求体过大", "multipart 请求无效")
		}
		name := part.FormName()
		if name == "reference_images" {
			if part.FileName() == "" || len(input.references) == maxReferences {
				return badInput(fmt.Sprintf("reference_images 需要是文件，最多 %d 张", maxReferences))
			}
			if err := input.saveReference(part, func(err error) *inputError {
				return bodyError(err, "multipart 请求体过大", "参考图上传失败")
			}); err != nil {
				return err
			}
			continue
		}
		if (name != "prompt" && name != "response_format" && name != "n") || fields[name] || part.FileName() != "" {
			return badInput("multipart 字段无效或重复")
		}
		fields[name] = true
		value, err := io.ReadAll(io.LimitReader(part, maxBodyBytes+1))
		if err != nil {
			return bodyError(err, "multipart 请求体过大", "multipart 字段无效")
		}
		if len(value) > maxBodyBytes {
			return &inputError{http.StatusRequestEntityTooLarge, "multipart 文本字段超过 16 KiB"}
		}
		switch name {
		case "prompt":
			input.Prompt = string(value)
		case "response_format":
			input.ResponseFormat = string(value)
		case "n":
			n, err := strconv.Atoi(string(value))
			if err != nil {
				return badInput("n 需要是 1 到 4 的整数")
			}
			input.N = &n
		}
	}
}

func (input *imageRequest) saveReference(src io.Reader, readFailure func(error) *inputError) *inputError {
	const failure = "暂时无法保存参考图"
	if input.dir == "" {
		dir, err := os.MkdirTemp("", "codexapi-refs-")
		if err != nil {
			return &inputError{http.StatusInternalServerError, failure}
		}
		input.dir = dir
	}
	path := filepath.Join(input.dir, fmt.Sprintf("reference-%d", len(input.references)+1))
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return &inputError{http.StatusInternalServerError, failure}
	}
	defer file.Close()

	size, err := io.Copy(file, io.LimitReader(src, maxReferenceBytes+1))
	if err != nil {
		return readFailure(err)
	}
	if size > maxReferenceBytes {
		return &inputError{http.StatusRequestEntityTooLarge, "单张参考图超过 6 MiB"}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return &inputError{http.StatusInternalServerError, failure}
	}
	config, format, err := image.DecodeConfig(file)
	if err != nil || (format != "png" && format != "jpeg") {
		return badInput("参考图需要是 PNG 或 JPEG")
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 4096 || config.Height > 4096 {
		return badInput("参考图的宽和高需要在 1 到 4096 像素之间")
	}
	// 文件名由服务生成，扩展名以解码出的格式为准。
	if err := os.Rename(path, path+"."+format); err != nil {
		return &inputError{http.StatusInternalServerError, failure}
	}
	input.references = append(input.references, path+"."+format)
	return nil
}
