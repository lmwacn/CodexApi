package httpapi

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReferenceCountLimit(t *testing.T) {
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	for _, count := range []int{5, 6} {
		keys := make([]string, count)
		for i := range keys {
			keys[i] = "references/sample.png"
		}
		payload, err := json.Marshal(imageRequest{Prompt: "Use the references.", ReferenceKeys: keys})
		if err != nil {
			t.Fatal(err)
		}
		var formData bytes.Buffer
		form := multipart.NewWriter(&formData)
		if err := form.WriteField("prompt", "Use the references."); err != nil {
			t.Fatal(err)
		}
		for range keys {
			part, err := form.CreateFormFile("reference_images", "sample.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(imageData.Bytes()); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		for _, request := range []struct {
			contentType string
			body        []byte
		}{{"application/json", payload}, {form.FormDataContentType(), formData.Bytes()}} {
			r := httptest.NewRequest(http.MethodPost, "/v1/images/generations", bytes.NewReader(request.body))
			r.Header.Set("Content-Type", request.contentType)
			input, requestErr := readImageRequest(httptest.NewRecorder(), r)
			input.cleanup()
			if count == 5 && (requestErr != nil || len(input.references)+len(input.ReferenceKeys) != count) {
				t.Fatalf("%s: expected five references, got %+v", request.contentType, requestErr)
			}
			if count == 6 && (requestErr == nil || requestErr.status != http.StatusBadRequest) {
				t.Fatalf("%s: expected HTTP 400 for six references, got %+v", request.contentType, requestErr)
			}
		}
	}
}
