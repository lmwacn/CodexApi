package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/lmwacn/CodexApi/internal/usage"
)

func TestAdminReadsAreIsolatedAndPaginated(t *testing.T) {
	const generationToken = "fixture-generation-token-that-is-long-enough"
	const adminToken = "fixture-management-token-that-is-long-enough"
	keys, err := LoadKeys(generationToken, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AdminTokenHash(keys, generationToken); err == nil {
		t.Fatal("generation token was accepted as admin token configuration")
	}
	admin, err := AdminTokenHash(keys, adminToken)
	if err != nil {
		t.Fatal(err)
	}
	db, err := usage.Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	var first, second int64
	for i, key := range []string{"default", "default", "retired"} {
		id, err := db.Begin(ctx, usage.Request{KeyID: key, ClientIP: "192.0.2.1"})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetInput(ctx, id, usage.Input{Prompt: "Draw a circle", Requested: 2}); err != nil {
			t.Fatal(err)
		}
		if err := db.Finish(ctx, id, usage.Result{
			Status: "partial", HTTPStatus: http.StatusAccepted, Generated: 2, Delivered: 1,
			Images: []usage.Image{{URL: "https://example.com/image.png", Bytes: 123}},
		}); err != nil {
			t.Fatal(err)
		}
		switch i {
		case 0:
			first = id
		case 1:
			second = id
		}
	}

	api := New(keys, nil, nil, Options{Audit: db, AdminTokenHash: admin})
	request := func(handler http.Handler, path, token string, status int, out any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("%s: HTTP %d, expected %d", path, response.Code, status)
		}
		body := response.Body.String()
		if strings.Contains(body, generationToken) || strings.Contains(body, adminToken) {
			t.Fatal("response contained a credential")
		}
		if out != nil {
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing no-store header")
			}
			if err := json.Unmarshal(response.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range []string{"keys", "usage", "requests"} {
		request(api, "/v1/admin/"+name, generationToken, 401, nil)
		request(api, "/v1/admin/"+name, "", 401, nil)
	}
	request(api, "/v1/images/jobs/unknown", adminToken, 401, nil)
	request(New(keys, nil, nil, Options{Audit: db}), "/v1/admin/keys", adminToken, 404, nil)

	var listed struct {
		Keys []struct {
			ID string `json:"key_id"`
		}
	}
	request(api, "/v1/admin/keys", adminToken, 200, &listed)
	if len(listed.Keys) != 1 || listed.Keys[0].ID != "default" {
		t.Fatalf("unexpected keys: %+v", listed)
	}
	var counts struct{ Usage []usage.Summary }
	request(api, "/v1/admin/usage?key_id=default", adminToken, 200, &counts)
	if len(counts.Usage) != 1 || counts.Usage[0] != (usage.Summary{
		KeyID: "default", Requests: 2, Requested: 4, Generated: 4, Delivered: 2, Partial: 2,
	}) {
		t.Fatalf("unexpected summary: %+v", counts)
	}
	var page struct {
		Requests   []usage.Entry
		NextBefore int64 `json:"next_before"`
	}
	request(api, "/v1/admin/requests?key_id=default&limit=1", adminToken, 200, &page)
	if len(page.Requests) != 1 || page.Requests[0].ID != second || page.NextBefore != second {
		t.Fatalf("unexpected first page: %+v", page)
	}
	row := page.Requests[0]
	if row.Prompt == nil || *row.Prompt != "Draw a circle" || row.ClientIP != "192.0.2.1" ||
		!strings.Contains(string(row.Images), "https://example.com/image.png") {
		t.Fatalf("unexpected request details: %+v", row)
	}
	page.NextBefore = 0
	request(api, "/v1/admin/requests?key_id=default&limit=1&before="+
		strconv.FormatInt(second, 10), adminToken, 200, &page)
	if len(page.Requests) != 1 || page.Requests[0].ID != first || page.NextBefore != 0 {
		t.Fatalf("unexpected last page: %+v", page)
	}
	request(api, "/v1/admin/requests?limit=51", adminToken, 400, nil)
	request(api, "/v1/admin/requests?before=0", adminToken, 400, nil)
}
