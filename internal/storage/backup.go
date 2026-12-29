package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
)

const backupFormatVersion = 1

var ErrInvalidBackup = errors.New("invalid backup")

type stateBackup struct {
	Version int    `json:"version"`
	Profile string `json:"profile"`
	SHA256  string `json:"sha256"`
	SQLite  []byte `json:"sqlite"`
}

// ExportState takes a point-in-time snapshot that includes committed WAL data.
func ExportState(ctx context.Context, databasePath, backupPath, profile string) error {
	payload, err := ReadStateBackup(ctx, databasePath, filepath.Dir(backupPath), profile)
	if err != nil {
		return err
	}
	return writeStateBackup(backupPath, payload, false)
}

// ReadStateBackup returns the same backup file format used by the CLI.
func ReadStateBackup(ctx context.Context, databasePath, workDir, profile string) ([]byte, error) {
	db, err := openBackupDB(databasePath, false)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return snapshotBackup(ctx, db, workDir, profile)
}

func snapshotBackup(ctx context.Context, db *sql.DB, directory, profile string) ([]byte, error) {
	dir, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	snapshot, err := os.CreateTemp(dir, ".appdgo-snapshot-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(snapshot.Name())
	if err := snapshot.Close(); err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", snapshot.Name()); err != nil {
		return nil, fmt.Errorf("snapshot SQLite: %w", err)
	}
	if err := validateBackupDB(ctx, snapshot.Name()); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(snapshot.Name())
	if err != nil {
		return nil, err
	}
	return json.Marshal(stateBackup{
		Version: backupFormatVersion, Profile: profile, SHA256: backupChecksum(data), SQLite: data,
	})
}

func writeStateBackup(path string, payload []byte, replace bool) error {
	staged, err := stageBackupData(path, payload)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return publishBackup(staged, path, replace)
}

// ImportState validates the backup before creating a new, standalone database.
func ImportState(ctx context.Context, backupPath, databasePath, profile string) error {
	payload, err := os.ReadFile(backupPath)
	if err != nil {
		return err
	}
	return RestoreState(ctx, payload, databasePath, profile)
}

// RestoreState validates a backup payload before publishing the recovered database.
func RestoreState(ctx context.Context, payload []byte, databasePath, profile string) error {
	var backup stateBackup
	if err := json.Unmarshal(payload, &backup); err != nil {
		return fmt.Errorf("%w: malformed AppDGo backup JSON", ErrInvalidBackup)
	}
	if backup.Version != backupFormatVersion {
		return fmt.Errorf("%w: unsupported backup format version %d", ErrInvalidBackup, backup.Version)
	}
	if backup.Profile != profile {
		return fmt.Errorf("%w: backup profile does not match %s", ErrInvalidBackup, profile)
	}
	if len(backup.SQLite) == 0 || backupChecksum(backup.SQLite) != backup.SHA256 {
		return fmt.Errorf("%w: SQLite checksum mismatch", ErrInvalidBackup)
	}
	staged, err := stageBackupData(databasePath, backup.SQLite)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if err := validateBackupDB(ctx, staged); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %v", ErrInvalidBackup, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(databasePath + suffix); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return errors.New("restore destination has SQLite sidecar files; choose a new path")
		}
	}
	return publishBackup(staged, databasePath, false)
}

func openBackupDB(path string, immutable bool) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "trusted_schema(OFF)")
	if immutable {
		q.Set("immutable", "1")
	}
	u.RawQuery = q.Encode()
	return sql.Open("sqlite", u.String())
}

func validateBackupDB(ctx context.Context, path string) error {
	db, err := openBackupDB(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := checkBackupSchema(ctx, db); err != nil {
		return err
	}
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
		return errors.New("backup failed SQLite integrity check")
	}
	return nil
}

func checkBackupSchema(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("could not read the backup's SQLite schema version")
	}
	if version < 1 || version > latestSchemaVersion {
		return fmt.Errorf("unsupported AppDGo SQLite schema version %d", version)
	}
	var tables int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table'
		AND (name IN ('runtime_settings', 'entities') OR (? >= 2 AND name IN ('app_instances', 'pagefire_settings'))
		OR (? >= 6 AND name = 'dashboard_layout') OR (? >= 7 AND name = 'app_history')
		OR (? >= 8 AND name = 'app_state') OR (? >= 9 AND name = 'mqtt_settings')
		OR (? >= 10 AND name = 'frigate_settings'))`, version, version, version, version, version, version).Scan(&tables)
	expected := 2
	if version >= 2 {
		expected = 4
	}
	if version >= 6 {
		expected++
	}
	if version >= 7 {
		expected++
	}
	if version >= 8 {
		expected++
	}
	if version >= 9 {
		expected++
	}
	if version >= 10 {
		expected++
	}
	if err != nil || tables != expected {
		return errors.New("backup is missing the required AppDGo SQLite tables")
	}
	return nil
}

func backupChecksum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func stageBackupData(path string, data []byte) (string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".appdgo-backup-*")
	if err != nil {
		return "", err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func publishBackup(staged, path string, replace bool) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	if replace {
		err = os.Rename(staged, path)
	} else {
		// A hard link publishes atomically without overwriting an existing file.
		err = os.Link(staged, path)
	}
	if err != nil {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("published %s but could not sync its directory: %w", path, err)
	}
	return nil
}

// OpenWithBackup configures the SQLite worker to back up committed writes.
func OpenWithBackup(databasePath, directory, profile string) (*Store, error) {
	if directory == "" {
		return Open(databasePath)
	}
	if profile != "real" && profile != "sim" {
		return nil, errors.New("automatic backup profile must be real or sim")
	}
	path, err := filepath.Abs(filepath.Join(directory, "appdgo-"+profile+".backup.json"))
	if err != nil {
		return nil, err
	}
	if existing, err := os.Stat(path); err == nil {
		source, err := os.Stat(databasePath)
		if errors.Is(err, os.ErrNotExist) || (err == nil && source.Size() == 0) {
			return nil, errors.New("automatic backup already exists but the database is missing or empty; restore the backup or choose another backup directory")
		}
		if err != nil {
			return nil, err
		}
		if os.SameFile(source, existing) {
			return nil, errors.New("automatic backup path refers to the live database")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	s, err := Open(databasePath)
	if err != nil {
		return nil, err
	}
	s.backup = func(ctx context.Context) error {
		payload, err := snapshotBackup(ctx, s.DB, filepath.Dir(path), profile)
		if err != nil {
			return err
		}
		return writeStateBackup(path, payload, true)
	}
	return s, nil
}
