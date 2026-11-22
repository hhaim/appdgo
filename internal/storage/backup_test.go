package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"appdgo/internal/model"
)

func TestStateBackupRoundTripWithLiveWAL(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	source := filepath.Join(dir, "live.sqlite")
	store, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.DB.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	settings, err := SaveSettings(store.DB, model.Settings{
		URL: "http://example.com", AccessToken: "test-token", Timezone: "Etc/UTC",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	entity := model.Entity{ID: "light.desk", Name: "Desk"}
	if err := SaveEntity(store.DB, entity); err != nil {
		t.Fatal(err)
	}
	pagefire, err := SavePageFire(store.DB, model.PageFireSettings{
		URL: "https://example.com", Key: "test-key", Enabled: true,
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	app, err := SaveApp(store.DB, model.AppConfig{
		ID: "desk", Type: "timer", Name: "Desk timer", Enabled: true, Config: []byte(`{"delay":30}`),
		SchemaVersion: 2, RoomName: "Office", Tags: []string{"lights"},
		SliderRanges: map[string]model.SliderRange{"delay": {Min: 10, Max: 60}},
	}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TABLE extra_state(value BLOB); INSERT INTO extra_state VALUES (x'1234');`); err != nil {
		t.Fatal(err)
	}
	mainOnly, err := openBackupDB(source, true)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	err = mainOnly.QueryRow("SELECT count(*) FROM runtime_settings").Scan(&count)
	mainOnly.Close()
	if err != nil || count != 0 {
		t.Fatalf("test data should reside in WAL: count %d, err %v", count, err)
	}
	tx, err := store.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE runtime_settings SET revision = 99"); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, "backup's ?# folder", "state.backup.json")
	if err := ExportState(ctx, source, backup, "real"); err != nil {
		t.Fatal(err)
	}
	if err := ExportState(ctx, source, backup, "real"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("export should refuse to replace the first backup: %v", err)
	}
	target := filepath.Join(dir, "recovered", "new.sqlite")
	if err := ImportState(ctx, backup, target, "real"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{backup, target} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("%s permissions: %v", path, info.Mode())
		}
	}
	restored, err := Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	gotSettings, entities, err := restored.Load()
	if err != nil || gotSettings != settings || !reflect.DeepEqual(entities, []model.Entity{entity}) {
		t.Fatal("settings or entity data failed to round trip", err)
	}
	apps, gotPageFire, err := restored.LoadPlatform()
	if err != nil || gotPageFire != pagefire || !reflect.DeepEqual(apps, []model.AppConfig{app}) {
		t.Fatal("app or PageFire data failed to round trip", err)
	}
	var extra []byte
	if err := restored.DB.QueryRow("SELECT value FROM extra_state").Scan(&extra); err != nil || !bytes.Equal(extra, []byte{0x12, 0x34}) {
		t.Fatal("extra SQLite state failed to round trip", err)
	}
}

func TestImportStateRejectsInvalidBackupAndProtectsDestination(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.sqlite")
	store, err := Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	path := filepath.Join(dir, "valid.backup.json")
	ctx := t.Context()
	if err := ExportState(ctx, source, path, "sim"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, want string
		change     func(*stateBackup)
	}{
		{"format", "unsupported backup format", func(b *stateBackup) { b.Version++ }},
		{"profile", "does not match", func(b *stateBackup) { b.Profile = "real" }},
		{"checksum", "checksum mismatch", func(b *stateBackup) { b.SQLite[0] ^= 1 }},
		{"schema", "unsupported AppDGo SQLite schema", func(b *stateBackup) {
			const userVersionOffset = 60 // SQLite database header
			binary.BigEndian.PutUint32(b.SQLite[userVersionOffset:], latestSchemaVersion+1)
			b.SHA256 = backupChecksum(b.SQLite)
		}},
		{"sqlite", "SQLite", func(b *stateBackup) {
			b.SQLite[0] ^= 1
			b.SHA256 = backupChecksum(b.SQLite)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var backup stateBackup
			if err := json.Unmarshal(raw, &backup); err != nil {
				t.Fatal(err)
			}
			test.change(&backup)
			data, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			invalid := filepath.Join(dir, "invalid.backup.json")
			if err := os.WriteFile(invalid, data, 0600); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "new.sqlite")
			if err := ImportState(ctx, invalid, target, "sim"); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q, got %v", test.want, err)
			}
			if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected import created a destination: %v", err)
			}
		})
	}
	target := filepath.Join(dir, "target.sqlite")
	original := []byte("untouched")
	if err := os.WriteFile(target, original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ImportState(ctx, path, target, "sim"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected an existing destination error, got %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("original destination changed: %v", err)
	}
	if err := os.WriteFile(target+"-other-wal", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ImportState(ctx, path, target+"-other", "sim"); err == nil || !strings.Contains(err.Error(), "sidecar") {
		t.Fatalf("expected an orphan sidecar error, got %v", err)
	}
}

func TestAutomaticBackupTracksSuccessfulWrites(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "live.sqlite")
	backupDir := filepath.Join(dir, "backups")
	store, err := OpenWithBackup(source, backupDir, "sim")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithCancel(t.Context())
	jobs, results := make(chan Job), make(chan Result)
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.Run(ctx, jobs, results)
	}()
	defer func() { cancel(); <-done }()
	save := func(expected int64, timezone string) error {
		jobs <- Job{Run: func(db *sql.DB) (any, error) {
			return SaveSettings(db, model.Settings{Timezone: timezone}, expected)
		}}
		return (<-results).Err
	}
	if err := save(0, "UTC"); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(backupDir, "appdgo-sim.backup.json")
	before, err := os.Stat(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := save(0, "stale"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected write conflict, got %v", err)
	}
	after, err := os.Stat(backup)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("failed write replaced the last good backup: %v", err)
	}
	if err := save(1, "Asia/Jerusalem"); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.sqlite")
	if _, err := OpenWithBackup(missing, backupDir, "sim"); err == nil || !strings.Contains(err.Error(), "database is missing or empty") {
		t.Fatalf("automatic backup must protect the last backup when the database is lost: %v", err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused startup should leave the source path alone: %v", err)
	}
	target := filepath.Join(dir, "restored.sqlite")
	if err := ImportState(ctx, backup, target, "sim"); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	settings, _, err := restored.Load()
	if err != nil || settings.Revision != 2 || settings.Timezone != "Asia/Jerusalem" {
		t.Fatal("automatic backup did not capture the last committed revision", err)
	}
}
