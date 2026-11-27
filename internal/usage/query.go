package usage

import (
	"context"
	"encoding/json"
)

type Summary struct {
	KeyID       string `json:"key_id"`
	Requests    int64  `json:"requests"`
	Requested   int64  `json:"requested"`
	Generated   int64  `json:"generated"`
	Delivered   int64  `json:"delivered"`
	Succeeded   int64  `json:"succeeded"`
	Partial     int64  `json:"partial"`
	Failed      int64  `json:"failed"`
	Rejected    int64  `json:"rejected"`
	Canceled    int64  `json:"canceled"`
	Running     int64  `json:"running"`
	Interrupted int64  `json:"interrupted"`
}

func (s *Store) Summarize(ctx context.Context, key string) ([]Summary, error) {
	query := `SELECT key_id, COUNT(*), COALESCE(SUM(requested_count), 0),
		COALESCE(SUM(generated_count), 0), COALESCE(SUM(delivered_count), 0),
		SUM(status='succeeded'), SUM(status='partial'), SUM(status='failed'), SUM(status='rejected'),
		SUM(status='canceled'), SUM(status='running'), SUM(status='interrupted')
		FROM generation_requests`
	var args []any
	if key != "" {
		query += " WHERE key_id = ?"
		args = append(args, key)
	}
	rows, err := s.db.QueryContext(ctx, query+" GROUP BY key_id ORDER BY key_id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []Summary{}
	for rows.Next() {
		var row Summary
		if err := rows.Scan(&row.KeyID, &row.Requests, &row.Requested, &row.Generated, &row.Delivered,
			&row.Succeeded, &row.Partial, &row.Failed, &row.Rejected, &row.Canceled, &row.Running, &row.Interrupted); err != nil {
			return nil, err
		}
		results = append(results, row)
	}
	return results, rows.Err()
}

type Entry struct {
	ID               int64           `json:"id"`
	KeyID            string          `json:"key_id"`
	ClientIP         string          `json:"client_ip"`
	PeerIP           string          `json:"peer_ip"`
	UserAgent        string          `json:"user_agent"`
	StartedAt        int64           `json:"started_at_ms"`
	FinishedAt       *int64          `json:"finished_at_ms"`
	Status           string          `json:"status"`
	HTTPStatus       *int            `json:"http_status"`
	JobID            string          `json:"job_id,omitempty"`
	Prompt           *string         `json:"prompt"`
	Requested        *int            `json:"requested_count"`
	ReferenceCount   *int            `json:"reference_count"`
	ReferenceObjects json.RawMessage `json:"reference_objects"`
	ResponseFormat   string          `json:"response_format,omitempty"`
	Generated        *int            `json:"generated_count"`
	Delivered        *int            `json:"delivered_count"`
	Images           json.RawMessage `json:"images"`
	Error            string          `json:"error,omitempty"`
}

func (s *Store) List(ctx context.Context, key string, before int64, limit int) ([]Entry, error) {
	query := `SELECT id, key_id, client_ip, peer_ip, user_agent, started_at_ms, finished_at_ms, status,
		http_status, COALESCE(job_id, ''), prompt, requested_count, reference_count,
		COALESCE(reference_objects_json, 'null'), COALESCE(response_format, ''),
		generated_count, delivered_count, COALESCE(images_json, 'null'), COALESCE(error, '')
		FROM generation_requests WHERE 1=1`
	var args []any
	if key != "" {
		query += " AND key_id = ?"
		args = append(args, key)
	}
	if before > 0 {
		query += " AND id < ?"
		args = append(args, before)
	}
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []Entry{}
	for rows.Next() {
		var row Entry
		var refs, images string
		if err := rows.Scan(&row.ID, &row.KeyID, &row.ClientIP, &row.PeerIP, &row.UserAgent, &row.StartedAt, &row.FinishedAt,
			&row.Status, &row.HTTPStatus, &row.JobID, &row.Prompt, &row.Requested, &row.ReferenceCount, &refs,
			&row.ResponseFormat, &row.Generated, &row.Delivered, &images, &row.Error); err != nil {
			return nil, err
		}
		row.ReferenceObjects, row.Images = json.RawMessage(refs), json.RawMessage(images)
		results = append(results, row)
	}
	return results, rows.Err()
}
