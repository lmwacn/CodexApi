package usage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestReopenPreservesRecordsAndMarksInterrupted(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "usage.db")
	db, err := Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	done, err := db.Begin(ctx, Request{KeyID: "studio-a"})
	if err != nil {
		t.Fatal(err)
	}
	active, err := db.Begin(ctx, Request{KeyID: "studio-a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Finish(ctx, done, Result{Status: "succeeded", Delivered: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetInput(ctx, active, Input{Prompt: "unfinished request", Requested: 2}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var status string
	var delivered int
	err = reopened.db.QueryRow("SELECT status, delivered_count FROM generation_requests WHERE id = ?", done).Scan(&status, &delivered)
	if err != nil || status != "succeeded" || delivered != 1 {
		t.Fatalf("completed request: %s %d %v", status, delivered, err)
	}
	var prompt string
	err = reopened.db.QueryRow("SELECT status, prompt FROM generation_requests WHERE id = ?", active).Scan(&status, &prompt)
	if err != nil || status != "interrupted" || prompt != "unfinished request" {
		t.Fatalf("interrupted request: %s %s %v", status, prompt, err)
	}
}
