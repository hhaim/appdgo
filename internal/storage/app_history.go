package storage

import (
	"database/sql"
	"encoding/json"
	"time"
)

const MaxAppHistoryBytes = 256 * 1024

type AppHistory struct {
	Version    int
	SourceKey  string
	CapturedAt time.Time
	Payload    json.RawMessage
}

func (s *Store) LoadAppHistory() (map[string]AppHistory, error) {
	rows, err := s.DB.Query(`SELECT app_id,version,source_key,captured_at,payload_json FROM app_history`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	history := make(map[string]AppHistory)
	for rows.Next() {
		var id, payload string
		var at int64
		var entry AppHistory
		if err := rows.Scan(&id, &entry.Version, &entry.SourceKey, &at, &payload); err != nil {
			return nil, err
		}
		entry.CapturedAt = time.Unix(0, at).UTC()
		entry.Payload = json.RawMessage(payload)
		history[id] = entry
	}
	return history, rows.Err()
}

func SaveAppHistory(db *sql.DB, history map[string]AppHistory) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, entry := range history {
		_, err := tx.Exec(`INSERT INTO app_history(app_id,version,source_key,captured_at,payload_json)
VALUES(?,?,?,?,?) ON CONFLICT(app_id) DO UPDATE SET version=excluded.version,
source_key=excluded.source_key,captured_at=excluded.captured_at,payload_json=excluded.payload_json`,
			id, entry.Version, entry.SourceKey, entry.CapturedAt.UnixNano(), string(entry.Payload))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
