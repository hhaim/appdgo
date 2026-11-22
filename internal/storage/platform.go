package storage

import (
	"appdgo/internal/model"
	"database/sql"
	"encoding/json"
	"errors"
)

func (s *Store) LoadPlatform() ([]model.AppConfig, model.PageFireSettings, error) {
	var pagefire model.PageFireSettings
	err := s.DB.QueryRow(`SELECT revision,url,ingestion_key,enabled FROM pagefire_settings WHERE id=1`).Scan(&pagefire.Revision, &pagefire.URL, &pagefire.Key, &pagefire.Enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, pagefire, err
	}
	rows, err := s.DB.Query(`SELECT id,type_id,name,enabled,revision,config_json,schema_version,room_name,tags_json,slider_ranges_json FROM app_instances ORDER BY id`)
	if err != nil {
		return nil, pagefire, err
	}
	defer rows.Close()
	apps := []model.AppConfig{}
	for rows.Next() {
		var a model.AppConfig
		var config, tags, ranges string
		if err := rows.Scan(&a.ID, &a.Type, &a.Name, &a.Enabled, &a.Revision, &config, &a.SchemaVersion, &a.RoomName, &tags, &ranges); err != nil {
			return nil, pagefire, err
		}
		if err := json.Unmarshal([]byte(tags), &a.Tags); err != nil {
			return nil, pagefire, err
		}
		if err := json.Unmarshal([]byte(ranges), &a.SliderRanges); err != nil {
			return nil, pagefire, err
		}
		a.Config = []byte(config)
		apps = append(apps, a)
	}
	return apps, pagefire, rows.Err()
}

func SaveApp(db *sql.DB, a model.AppConfig, expected int64, create bool) (model.AppConfig, error) {
	tx, err := db.Begin()
	if err != nil {
		return a, err
	}
	defer tx.Rollback()
	a, err = saveApp(tx, a, expected, create)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
}

// CreateApps appends all instances in one transaction.
func CreateApps(db *sql.DB, apps []model.AppConfig) ([]model.AppConfig, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	committed := make([]model.AppConfig, 0, len(apps))
	for _, app := range apps {
		saved, err := saveApp(tx, app, 0, true)
		if err != nil {
			return nil, err
		}
		committed = append(committed, saved)
	}
	return committed, tx.Commit()
}

func saveApp(tx *sql.Tx, a model.AppConfig, expected int64, create bool) (model.AppConfig, error) {
	if a.Tags == nil {
		a.Tags = []string{}
	}
	tags, err := json.Marshal(a.Tags)
	if err != nil {
		return a, err
	}
	if a.SliderRanges == nil {
		a.SliderRanges = map[string]model.SliderRange{}
	}
	ranges, err := json.Marshal(a.SliderRanges)
	if err != nil {
		return a, err
	}
	var current int64
	err = tx.QueryRow(`SELECT revision FROM app_instances WHERE id=?`, a.ID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return a, err
	}
	if (create && err == nil) || (!create && errors.Is(err, sql.ErrNoRows)) || current != expected {
		return a, ErrConflict
	}
	a.Revision = current + 1
	if a.SchemaVersion == 0 {
		a.SchemaVersion = 1
	}
	_, err = tx.Exec(`INSERT INTO app_instances(id,type_id,name,enabled,revision,config_json,schema_version,room_name,tags_json,slider_ranges_json) VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET type_id=excluded.type_id,name=excluded.name,enabled=excluded.enabled,revision=excluded.revision,config_json=excluded.config_json,schema_version=excluded.schema_version,room_name=excluded.room_name,tags_json=excluded.tags_json,slider_ranges_json=excluded.slider_ranges_json`, a.ID, a.Type, a.Name, a.Enabled, a.Revision, string(a.Config), a.SchemaVersion, a.RoomName, string(tags), string(ranges))
	if err != nil {
		return a, err
	}
	return a, nil
}

func DeleteApp(db *sql.DB, id string, expected int64) error {
	result, err := db.Exec(`DELETE FROM app_instances WHERE id=? AND revision=?`, id, expected)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func SavePageFire(db *sql.DB, s model.PageFireSettings, expected int64) (model.PageFireSettings, error) {
	tx, err := db.Begin()
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow(`SELECT revision FROM pagefire_settings WHERE id=1`).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, err
	}
	if current != expected {
		return s, ErrConflict
	}
	s.Revision = current + 1
	_, err = tx.Exec(`INSERT INTO pagefire_settings(id,revision,url,ingestion_key,enabled) VALUES(1,?,?,?,?) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,url=excluded.url,ingestion_key=excluded.ingestion_key,enabled=excluded.enabled`, s.Revision, s.URL, s.Key, s.Enabled)
	if err != nil {
		return s, err
	}
	return s, tx.Commit()
}
