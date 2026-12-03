package storage

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appdgo/internal/model"
)

func TestAppHistoryByteLimitPreservesCommittedCheckpoint(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "history.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := CreateApps(db.DB, []model.AppConfig{
		{ID: "first", Type: "test", Name: "First", Config: json.RawMessage(`{}`)},
		{ID: "second", Type: "test", Name: "Second", Config: json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatal(err)
	}
	first := AppHistory{Version: 1, SourceKey: "test", CapturedAt: time.Unix(1, 0), Payload: json.RawMessage(`{"count":1}`)}
	if err := SaveAppHistory(db.DB, map[string]AppHistory{"first": first}); err != nil {
		t.Fatal(err)
	}
	large := first
	large.Payload = json.RawMessage(`"` + strings.Repeat("é", MaxAppHistoryBytes/2) + `"`)
	updated := first
	updated.CapturedAt = first.CapturedAt.Add(time.Hour)
	if err := SaveAppHistory(db.DB, map[string]AppHistory{"first": updated, "second": large}); err == nil {
		t.Fatal("SQLite accepted a payload over the byte limit")
	}
	history, err := db.LoadAppHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 1 || !history["first"].CapturedAt.Equal(first.CapturedAt) {
		t.Fatalf("failed batch changed the committed checkpoint: %v", history)
	}
}
