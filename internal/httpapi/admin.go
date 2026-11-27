package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/lmwacn/CodexApi/internal/usage"
)

func AdminTokenHash(keys Keyring, token string) (*[sha256.Size]byte, error) {
	if token == "" {
		return nil, nil
	}
	if len(token) < 32 || len(strings.Fields(token)) != 1 || strings.TrimSpace(token) != token {
		return nil, errors.New("CODEX_ADMIN_TOKEN 至少需要 32 字节，且不能包含空白")
	}
	digest := sha256.Sum256([]byte(token))
	if _, exists := keys.keys[digest]; exists {
		return nil, errors.New("CODEX_ADMIN_TOKEN 需要独立于生图 token")
	}
	return &digest, nil
}

func (api *handler) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		digest, ok := bearerHash(r)
		if !ok || subtle.ConstantTimeCompare(digest[:], api.options.AdminTokenHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "需要有效的管理员 token")
			return
		}
		next(w, r)
	}
}

func (api *handler) adminKeys(w http.ResponseWriter, _ *http.Request) {
	type key struct {
		ID string `json:"key_id"`
	}
	results := make([]key, 0, len(api.keys.keys))
	for _, id := range api.keys.keys {
		results = append(results, key{ID: id})
	}
	sort.Slice(results, func(i, j int) bool { return results[i].ID < results[j].ID })
	writeJSON(w, http.StatusOK, map[string]any{"keys": results})
}

func (api *handler) adminUsage(w http.ResponseWriter, r *http.Request) {
	key, ok := adminKeyFilter(w, r)
	if !ok {
		return
	}
	results, err := api.options.Audit.Summarize(r.Context(), key)
	if err != nil {
		adminQueryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"usage": results})
}

func (api *handler) adminRequests(w http.ResponseWriter, r *http.Request) {
	key, ok := adminKeyFilter(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	limit := 20
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 50 {
			writeError(w, http.StatusBadRequest, "limit 需要是 1 到 50 的整数")
			return
		}
	}
	var before int64
	if query.Has("before") {
		var err error
		before, err = strconv.ParseInt(query.Get("before"), 10, 64)
		if err != nil || before < 1 {
			writeError(w, http.StatusBadRequest, "before 需要是正整数请求 ID")
			return
		}
	}
	results, err := api.options.Audit.List(r.Context(), key, before, limit+1)
	if err != nil {
		adminQueryError(w, err)
		return
	}
	response := struct {
		Requests   []usage.Entry `json:"requests"`
		NextBefore int64         `json:"next_before,omitempty"`
	}{Requests: results}
	if len(results) > limit {
		response.Requests = results[:limit]
		response.NextBefore = results[limit-1].ID
	}
	writeJSON(w, http.StatusOK, response)
}

func adminKeyFilter(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.URL.Query().Get("key_id")
	if key != "" && !keyIDPattern.MatchString(key) {
		writeError(w, http.StatusBadRequest, "key_id 无效")
		return "", false
	}
	return key, true
}

func adminQueryError(w http.ResponseWriter, err error) {
	log.Printf("查询生图用量失败: %v", err)
	writeError(w, http.StatusInternalServerError, "查询用量失败")
}
