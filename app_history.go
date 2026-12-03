package appdgo

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"appdgo/internal/storage"
)

// MaxDashboardHistoryBytes limits the JSON payload for one app instance.
const MaxDashboardHistoryBytes = storage.MaxAppHistoryBytes

// DashboardHistory opts a configured app instance into hourly checkpoints.
// Both hooks run in G1. Restore runs before Initialize and receives the
// checkpoint time so charts can show the gap before fresh observations.
type DashboardHistory struct {
	Version int
	// Source identifies the configured observations represented in the history.
	Source   string
	Snapshot func(now time.Time) (json.RawMessage, error)
	Restore  func(now, capturedAt time.Time, payload json.RawMessage) error
}

func runHistoryHook(hook func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("dashboard history hook panicked")
		}
	}()
	return hook()
}

func (r *Runtime) restoreDashboardHistory(id string, a *appInstance) {
	hook := a.spec.DashboardHistory
	config, configured := r.instances[id]
	if hook == nil || hook.Restore == nil || !configured {
		return
	}
	source := config.Type + "\x00" + r.settings.URL + "\x00" + r.location.String() + "\x00" + hook.Source
	a.historySource = fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	entry, ok := r.dashboardHistory[id]
	now := r.now().In(r.location)
	if !ok || entry.Version != hook.Version || entry.SourceKey != a.historySource || entry.CapturedAt.After(now) {
		return
	}
	if err := runHistoryHook(func() error {
		return hook.Restore(now, entry.CapturedAt, bytes.Clone(entry.Payload))
	}); err != nil {
		r.logLevel(slog.LevelWarn, "app=%s dashboard history restore failed: %v", id, err)
	}
}

// Retain the latest observations across execution replacement, including
// updates collected since the last hourly SQLite checkpoint.
func (r *Runtime) retainDashboardHistory(now time.Time) {
	for id, a := range r.apps {
		hook := a.spec.DashboardHistory
		if hook == nil || hook.Version <= 0 || hook.Snapshot == nil || a.historySource == "" ||
			!a.initialized || a.err != "" || r.instancePending[id] {
			continue
		}
		var payload json.RawMessage
		err := runHistoryHook(func() error {
			var err error
			payload, err = hook.Snapshot(now)
			return err
		})
		if err != nil || len(payload) > storage.MaxAppHistoryBytes || !json.Valid(payload) {
			r.logLevel(slog.LevelWarn, "app=%s dashboard history snapshot invalid or over 256 KiB: %v", id, err)
			continue
		}
		r.dashboardHistory[id] = storage.AppHistory{
			Version: hook.Version, SourceKey: a.historySource,
			CapturedAt: now, Payload: bytes.Clone(payload),
		}
		r.historyDirty[id] = true
	}
}

func (r *Runtime) checkpointDashboardHistory(now time.Time) {
	if r.historyDue.IsZero() || now.Before(r.historyDue) {
		return
	}
	r.historyDue = now.Add(time.Hour)
	r.retainDashboardHistory(now.In(r.location))
	const jobID = "dashboard-history"
	if r.dbCallbacks[jobID] != nil {
		return
	}
	batch := make(map[string]storage.AppHistory, len(r.historyDirty))
	for id := range r.historyDirty {
		if !r.instancePending[id] {
			batch[id] = r.dashboardHistory[id]
		}
	}
	if len(batch) == 0 {
		return
	}
	job := storage.Job{ID: jobID, Run: func(db *sql.DB) (any, error) {
		return nil, storage.SaveAppHistory(db, batch)
	}}
	select {
	case r.dbJobs <- job:
		for id := range batch {
			delete(r.historyDirty, id)
		}
		r.dbCallbacks[jobID] = func(result storage.Result) {
			if result.Err != nil {
				for id := range batch {
					if _, exists := r.dashboardHistory[id]; exists {
						r.historyDirty[id] = true
					}
				}
				r.logLevel(slog.LevelWarn, "dashboard history checkpoint failed: %v", result.Err)
			}
		}
	default:
		r.logLevel(slog.LevelWarn, "dashboard history checkpoint skipped: SQLite queue is full")
	}
}
