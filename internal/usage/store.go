package usage

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

type Request struct {
	KeyID     string
	ClientIP  string
	PeerIP    string
	UserAgent string
}

type Input struct {
	Prompt           string
	Requested        int
	ReferenceCount   int
	ReferenceObjects []string
	ResponseFormat   string
}

type Image struct {
	Store string `json:"store,omitempty"`
	Key   string `json:"key,omitempty"`
	URL   string `json:"url,omitempty"`
	Bytes int    `json:"bytes"`
}

type Result struct {
	JobID      string
	HTTPStatus int
	Status     string
	Generated  int
	Delivered  int
	Images     []Image
	Error      string
}

func Open(filename string) (*Store, error) {
	path, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = file.Chmod(0600)
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	address := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(3000)&_pragma=journal_mode(WAL)"}
	db, err := sql.Open("sqlite", address.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`
CREATE TABLE IF NOT EXISTS generation_requests (
    id INTEGER PRIMARY KEY,
    key_id TEXT NOT NULL,
    client_ip TEXT NOT NULL,
    peer_ip TEXT NOT NULL,
    user_agent TEXT NOT NULL,
    started_at_ms INTEGER NOT NULL,
    finished_at_ms INTEGER,
    status TEXT NOT NULL DEFAULT 'running',
    http_status INTEGER,
    job_id TEXT,
    prompt TEXT,
    requested_count INTEGER,
    reference_count INTEGER,
    reference_objects_json TEXT,
    response_format TEXT,
    generated_count INTEGER,
    delivered_count INTEGER,
    images_json TEXT,
    error TEXT
);
CREATE INDEX IF NOT EXISTS generation_requests_key_started ON generation_requests(key_id, started_at_ms);
CREATE INDEX IF NOT EXISTS generation_requests_job ON generation_requests(job_id) WHERE job_id IS NOT NULL;
`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("UPDATE generation_requests SET status = 'interrupted', finished_at_ms = ?, error = ? WHERE status = 'running'",
		time.Now().UnixMilli(), "服务重启，任务未写入完成状态"); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Begin(ctx context.Context, r Request) (int64, error) {
	row, err := s.db.ExecContext(ctx, `INSERT INTO generation_requests
		(key_id, client_ip, peer_ip, user_agent, started_at_ms) VALUES (?, ?, ?, ?, ?)`,
		r.KeyID, r.ClientIP, r.PeerIP, r.UserAgent, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return row.LastInsertId()
}

func (s *Store) SetInput(ctx context.Context, id int64, input Input) error {
	objects, err := json.Marshal(input.ReferenceObjects)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE generation_requests SET prompt = ?, requested_count = ?,
		reference_count = ?, reference_objects_json = ?, response_format = ? WHERE id = ?`,
		input.Prompt, input.Requested, input.ReferenceCount, string(objects), input.ResponseFormat, id)
	return err
}

func (s *Store) SetJob(ctx context.Context, id int64, jobID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE generation_requests SET http_status = 202, job_id = ? WHERE id = ? AND status = 'running'`, jobID, id)
	return err
}

func (s *Store) Finish(ctx context.Context, id int64, result Result) error {
	images, err := json.Marshal(result.Images)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE generation_requests SET finished_at_ms = ?, status = ?,
		http_status = NULLIF(?, 0), job_id = NULLIF(?, ''), generated_count = ?, delivered_count = ?,
		images_json = ?, error = NULLIF(?, '') WHERE id = ?`,
		time.Now().UnixMilli(), result.Status, result.HTTPStatus, result.JobID, result.Generated,
		result.Delivered, string(images), result.Error, id)
	return err
}
