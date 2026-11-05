package storage

import (
	"appdgo/internal/model"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestVersionOneMigrationPreservesExistingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE runtime_settings(id INTEGER PRIMARY KEY,revision INTEGER,hass_url TEXT,access_token TEXT,timezone TEXT,updated_at TEXT);CREATE TABLE entities(entity_id TEXT PRIMARY KEY,name TEXT,created_at TEXT);INSERT INTO entities VALUES('light.legacy','Legacy','now');PRAGMA user_version=1;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_, entities, err := store.Load()
	if err != nil || len(entities) != 1 || entities[0].ID != "light.legacy" {
		t.Fatal("migration lost v1 data", err)
	}
	config := model.AppConfig{ID: "test", Type: "test", Name: "Test", Config: []byte(`{}`)}
	if _, err := SaveApp(store.DB, config, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveApp(store.DB, config, 0, true); err != ErrConflict {
		t.Fatal("duplicate creation did not conflict")
	}
	if _, err := store.DB.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveApp(store.DB, config, 1, false); err == nil {
		t.Fatal("read-only database accepted config write")
	}
	apps, _, err := store.LoadPlatform()
	if err != nil || len(apps) != 1 || apps[0].Revision != 1 {
		t.Fatal("failed write changed saved config", err)
	}
}

func TestVersionTwoMigrationPreservesInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE app_instances(id TEXT PRIMARY KEY,type_id TEXT NOT NULL,name TEXT NOT NULL,enabled INTEGER NOT NULL,revision INTEGER NOT NULL,config_json TEXT NOT NULL);CREATE TABLE pagefire_settings(id INTEGER PRIMARY KEY,revision INTEGER,url TEXT,ingestion_key TEXT,enabled INTEGER);INSERT INTO app_instances VALUES('legacy','test','Legacy',1,7,'{"limit":2000}');PRAGMA user_version=2;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	apps, _, err := store.LoadPlatform()
	if err != nil || len(apps) != 1 || apps[0].SchemaVersion != 1 || apps[0].Revision != 7 || string(apps[0].Config) != `{"limit":2000}` {
		t.Fatal("migration changed saved instance", apps, err)
	}
}
