package storage

import (
	"appdgo/internal/model"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCreateAppsRollsBackOnConflict(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "bulk.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	existing := model.AppConfig{ID: "existing", Type: "test", Name: "Existing", Config: []byte(`{}`)}
	saved, err := SaveApp(store.DB, existing, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	next := model.AppConfig{ID: "next", Type: "test", Name: "Next", Config: []byte(`{}`)}
	existing.Name = "Conflicting name"
	if _, err := CreateApps(store.DB, []model.AppConfig{next, existing}); err != ErrConflict {
		t.Fatalf("expected a conflict when appending an existing ID, got %v", err)
	}
	apps, _, err := store.LoadPlatform()
	if err != nil || !reflect.DeepEqual(apps, []model.AppConfig{saved}) {
		t.Fatalf("partial batch committed: %+v, %v", apps, err)
	}
}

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

func TestVersionThreeMigrationAndInstanceMetadataPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE app_instances(id TEXT PRIMARY KEY,type_id TEXT NOT NULL,name TEXT NOT NULL,enabled INTEGER NOT NULL,revision INTEGER NOT NULL,config_json TEXT NOT NULL,schema_version INTEGER NOT NULL DEFAULT 1);
CREATE TABLE pagefire_settings(id INTEGER PRIMARY KEY,revision INTEGER,url TEXT,ingestion_key TEXT,enabled INTEGER);
INSERT INTO app_instances VALUES('legacy','test','Legacy',1,7,'{"limit":2000}',1);
PRAGMA user_version=3;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	apps, _, err := store.LoadPlatform()
	if err != nil || len(apps) != 1 {
		t.Fatal(apps, err)
	}
	a := apps[0]
	if a.RoomName != "" || a.Tags == nil || len(a.Tags) != 0 || a.Revision != 7 || string(a.Config) != `{"limit":2000}` {
		t.Fatal("migration changed existing data or metadata defaults", a)
	}
	a.RoomName, a.Tags = "bedroom", []string{"global", "timer"}
	if _, err = SaveApp(store.DB, a, 7, false); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	apps, _, err = store.LoadPlatform()
	if err != nil || len(apps) != 1 || apps[0].RoomName != "bedroom" || !reflect.DeepEqual(apps[0].Tags, a.Tags) || apps[0].Revision != 8 || string(apps[0].Config) != string(a.Config) {
		t.Fatal("instance metadata did not survive reopen", apps, err)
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

func TestVersionFourSliderRangeMigrationAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v4.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE app_instances(id TEXT PRIMARY KEY,type_id TEXT NOT NULL,name TEXT NOT NULL,enabled INTEGER NOT NULL,revision INTEGER NOT NULL,config_json TEXT NOT NULL,schema_version INTEGER NOT NULL,room_name TEXT NOT NULL,tags_json TEXT NOT NULL);
CREATE TABLE pagefire_settings(id INTEGER PRIMARY KEY,revision INTEGER,url TEXT,ingestion_key TEXT,enabled INTEGER);
INSERT INTO app_instances VALUES('legacy','test','Legacy',1,9,'{"level":60}',1,'bedroom','["timer"]');
PRAGMA user_version=4;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	apps, _, err := store.LoadPlatform()
	if err != nil || len(apps) != 1 || apps[0].Revision != 9 || apps[0].RoomName != "bedroom" || len(apps[0].SliderRanges) != 0 || string(apps[0].Config) != `{"level":60}` {
		t.Fatal("migration lost existing instance data", apps, err)
	}
	apps[0].SliderRanges = map[string]model.SliderRange{"level": {Min: 10, Max: 90}}
	if _, err := SaveApp(store.DB, apps[0], 9, false); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	apps, _, err = store.LoadPlatform()
	if err != nil || len(apps) != 1 || apps[0].SliderRanges["level"] != (model.SliderRange{Min: 10, Max: 90}) || apps[0].Revision != 10 || !reflect.DeepEqual(apps[0].Tags, []string{"timer"}) {
		t.Fatal("slider ranges or metadata did not persist", apps, err)
	}
}
