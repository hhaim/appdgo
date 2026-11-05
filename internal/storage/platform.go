package storage

import (
	"appdgo/internal/model"
	"database/sql"
	"errors"
)

func (s *Store) LoadPlatform() ([]model.AppConfig, model.PageFireSettings, error) {
	var pagefire model.PageFireSettings
	err := s.DB.QueryRow(`SELECT revision,url,ingestion_key,enabled FROM pagefire_settings WHERE id=1`).Scan(&pagefire.Revision, &pagefire.URL, &pagefire.Key, &pagefire.Enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, pagefire, err
	}
	rows, err := s.DB.Query(`SELECT id,type_id,name,enabled,revision,config_json,schema_version FROM app_instances ORDER BY id`)
	if err != nil {
		return nil, pagefire, err
	}
	defer rows.Close()
	apps := []model.AppConfig{}
	for rows.Next() {
		var a model.AppConfig
		var config string
		if err := rows.Scan(&a.ID, &a.Type, &a.Name, &a.Enabled, &a.Revision, &config, &a.SchemaVersion); err != nil {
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
	_, err = tx.Exec(`INSERT INTO app_instances(id,type_id,name,enabled,revision,config_json,schema_version) VALUES(?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET type_id=excluded.type_id,name=excluded.name,enabled=excluded.enabled,revision=excluded.revision,config_json=excluded.config_json,schema_version=excluded.schema_version`, a.ID, a.Type, a.Name, a.Enabled, a.Revision, string(a.Config), a.SchemaVersion)
	if err != nil {
		return a, err
	}
	return a, tx.Commit()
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
