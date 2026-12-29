package storage

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"appdgo/internal/model"
	_ "modernc.org/sqlite"
)

var ErrConflict = errors.New("settings changed; reload the current revision before saving")

const latestSchemaVersion = 10

type Store struct {
	DB     *sql.DB
	backup func(context.Context) error
}
type Job struct {
	ID  string
	Run func(*sql.DB) (any, error)
}
type Result struct {
	ID    string
	Value any
	Err   error
}

func Open(path string) (*Store, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}
	f.Close()
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	q.Add("_pragma", "foreign_keys(ON)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var version int
	if err = db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		db.Close()
		return nil, err
	}
	if version > latestSchemaVersion {
		db.Close()
		return nil, errors.New("database schema is newer than this AppDGo binary")
	}
	if version == 0 {
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS runtime_settings(id INTEGER PRIMARY KEY CHECK(id=1),revision INTEGER NOT NULL,hass_url TEXT NOT NULL,access_token TEXT NOT NULL,timezone TEXT NOT NULL,updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS entities(entity_id TEXT PRIMARY KEY,name TEXT NOT NULL,created_at TEXT NOT NULL);
PRAGMA user_version=1;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	if version < 2 {
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		_, err = tx.Exec(`CREATE TABLE app_instances(id TEXT PRIMARY KEY,type_id TEXT NOT NULL,name TEXT NOT NULL,enabled INTEGER NOT NULL,revision INTEGER NOT NULL,config_json TEXT NOT NULL);
CREATE TABLE pagefire_settings(id INTEGER PRIMARY KEY CHECK(id=1),revision INTEGER NOT NULL,url TEXT NOT NULL,ingestion_key TEXT NOT NULL,enabled INTEGER NOT NULL);
PRAGMA user_version=2;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 3 {
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		_, err = tx.Exec(`ALTER TABLE app_instances ADD COLUMN schema_version INTEGER NOT NULL DEFAULT 1; PRAGMA user_version=3;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 4 {
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		_, err = tx.Exec(`ALTER TABLE app_instances ADD COLUMN room_name TEXT NOT NULL DEFAULT '';
ALTER TABLE app_instances ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]';
PRAGMA user_version=4;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 5 {
		tx, beginErr := db.Begin()
		if beginErr != nil {
			db.Close()
			return nil, beginErr
		}
		_, err = tx.Exec(`ALTER TABLE app_instances ADD COLUMN slider_ranges_json TEXT NOT NULL DEFAULT '{}'; PRAGMA user_version=5;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 6 {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`CREATE TABLE dashboard_layout(
instance_id TEXT PRIMARY KEY NOT NULL REFERENCES app_instances(id) ON DELETE CASCADE,
position INTEGER NOT NULL CHECK(position>=0), hidden INTEGER NOT NULL CHECK(hidden IN (0,1)));
PRAGMA user_version=6;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 7 {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`CREATE TABLE app_history(
app_id TEXT PRIMARY KEY NOT NULL REFERENCES app_instances(id) ON DELETE CASCADE,
version INTEGER NOT NULL CHECK(version>0), source_key TEXT NOT NULL, captured_at INTEGER NOT NULL,
payload_json TEXT NOT NULL CHECK(length(CAST(payload_json AS BLOB))<=262144 AND json_valid(payload_json)));
PRAGMA user_version=7;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 8 {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`CREATE TABLE app_state(
app_id TEXT PRIMARY KEY NOT NULL REFERENCES app_instances(id) ON DELETE CASCADE,
payload_json TEXT NOT NULL CHECK(length(CAST(payload_json AS BLOB))<=16384 AND json_valid(payload_json)));
PRAGMA user_version=8;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 9 {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`CREATE TABLE mqtt_settings(
id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, publisher_id TEXT NOT NULL,
enabled INTEGER NOT NULL, host TEXT NOT NULL, port INTEGER NOT NULL, tls INTEGER NOT NULL,
username TEXT NOT NULL, password TEXT NOT NULL, discovery_prefix TEXT NOT NULL, birth_topic TEXT NOT NULL);
PRAGMA user_version=9;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	if version < 10 {
		tx, err := db.Begin()
		if err != nil {
			db.Close()
			return nil, err
		}
		_, err = tx.Exec(`CREATE TABLE frigate_settings(
id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL, url TEXT NOT NULL,
telegram_chat_id TEXT NOT NULL, telegram_bot_token TEXT NOT NULL);
PRAGMA user_version=10;`)
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{DB: db}, nil
}
func (s *Store) Close() error { return s.DB.Close() }
func (s *Store) Load() (model.Settings, []model.Entity, error) {
	var settings model.Settings
	err := s.DB.QueryRow(`SELECT revision,hass_url,access_token,timezone FROM runtime_settings WHERE id=1`).Scan(&settings.Revision, &settings.URL, &settings.AccessToken, &settings.Timezone)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return settings, nil, err
	}
	rows, err := s.DB.Query(`SELECT entity_id,name FROM entities ORDER BY entity_id`)
	if err != nil {
		return settings, nil, err
	}
	defer rows.Close()
	entities := []model.Entity{}
	for rows.Next() {
		var e model.Entity
		if err = rows.Scan(&e.ID, &e.Name); err != nil {
			return settings, nil, err
		}
		entities = append(entities, e)
	}
	return settings, entities, rows.Err()
}

// Run owns all runtime SQL work. Every admitted job receives one result; shutdown
// waits for an in-flight transaction, while unstarted jobs remain uncommitted.
func (s *Store) Run(ctx context.Context, jobs <-chan Job, results chan<- Result) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-jobs:
			value, err := job.Run(s.DB)
			if err == nil && s.backup != nil {
				if backupErr := s.backup(context.WithoutCancel(ctx)); backupErr != nil {
					slog.Warn("SQLite backup failed", "error", backupErr)
				}
			}
			select {
			case results <- Result{job.ID, value, err}:
			case <-ctx.Done():
				return
			}
		}
	}
}

func SaveSettings(db *sql.DB, s model.Settings, expected int64) (model.Settings, error) {
	tx, err := db.Begin()
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow(`SELECT revision FROM runtime_settings WHERE id=1`).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, err
	}
	if current != expected {
		return s, ErrConflict
	}
	s.Revision = current + 1
	_, err = tx.Exec(`INSERT INTO runtime_settings(id,revision,hass_url,access_token,timezone,updated_at) VALUES(1,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,hass_url=excluded.hass_url,access_token=excluded.access_token,timezone=excluded.timezone,updated_at=excluded.updated_at`, s.Revision, s.URL, s.AccessToken, s.Timezone, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return s, err
	}
	return s, tx.Commit()
}
func SaveEntity(db *sql.DB, e model.Entity) error {
	_, err := db.Exec(`INSERT INTO entities(entity_id,name,created_at) VALUES(?,?,?) ON CONFLICT(entity_id) DO UPDATE SET name=excluded.name`, e.ID, e.Name, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
func DeleteEntity(db *sql.DB, id string) error {
	_, err := db.Exec(`DELETE FROM entities WHERE entity_id=?`, id)
	return err
}
