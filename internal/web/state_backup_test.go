package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"appdgo/internal/model"
	"appdgo/internal/storage"
)

func TestStateBackupAPI(t *testing.T) {
	const exportPath = "/api/state/export"
	const importPath = "/api/state/import"
	database := filepath.Join(t.TempDir(), "app.sqlite")
	store, err := storage.Open(database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	saved, err := storage.SaveSettings(store.DB, model.Settings{
		URL: "http://example.com", Timezone: "UTC", AccessToken: "test-backup-token",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	handler := (&Server{DatabasePath: database, Profile: "sim", AdminPassword: "admin-secret"}).Handler()
	send := func(path string, body []byte, edit func(*http.Request)) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8080"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AppdGo", "1")
		req.SetBasicAuth("admin", "admin-secret")
		if edit != nil {
			edit(req)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	for _, route := range []string{exportPath, importPath} {
		for _, test := range []struct {
			header, value string
			code          int
		}{
			{"Authorization", "", http.StatusUnauthorized},
			{"X-AppdGo", "", http.StatusForbidden},
			{"Origin", "http://elsewhere.example", http.StatusForbidden},
		} {
			w := send(route, nil, func(req *http.Request) { req.Header.Set(test.header, test.value) })
			if w.Code != test.code {
				t.Fatalf("%s with %s: got %d, want %d", route, test.header, w.Code, test.code)
			}
		}
	}
	export := send(exportPath, nil, nil)
	if export.Code != http.StatusOK || export.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(export.Header().Get("Content-Disposition"), `attachment; filename="appdgo-sim-`) {
		t.Fatalf("backup download: %d %v", export.Code, export.Header())
	}
	backup := export.Body.Bytes()
	wrongProfile := bytes.Replace(backup, []byte(`"profile":"sim"`), []byte(`"profile":"real"`), 1)
	invalid := send(importPath, wrongProfile, nil)
	if invalid.Code != http.StatusUnprocessableEntity || !strings.Contains(invalid.Body.String(), "profile") {
		t.Fatalf("wrong-profile upload: %d %s", invalid.Code, invalid.Body.String())
	}
	oversized := send(importPath, nil, func(req *http.Request) { req.ContentLength = maxStateBackupUpload + 1 })
	if oversized.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload: %d", oversized.Code)
	}
	live, err := storage.SaveSettings(store.DB, model.Settings{
		URL: saved.URL, Timezone: saved.Timezone, AccessToken: "new-live-token",
	}, saved.Revision)
	if err != nil {
		t.Fatal(err)
	}
	restore := send(importPath, backup, func(req *http.Request) {
		req.Header.Set("Content-Type", "application/octet-stream")
	})
	if restore.Code != http.StatusCreated {
		t.Fatalf("restore: %d %s", restore.Code, restore.Body.String())
	}
	var result struct {
		DatabasePath string `json:"database_path"`
	}
	if err := json.Unmarshal(restore.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(result.DatabasePath) != filepath.Dir(database) || result.DatabasePath == database {
		t.Fatalf("restore path must be a separate file beside the live database: %q", result.DatabasePath)
	}
	info, err := os.Stat(result.DatabasePath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("restore must create an owner-only file: %v", err)
	}
	recovered, err := storage.Open(result.DatabasePath)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if settings, _, err := recovered.Load(); err != nil || settings != saved {
		t.Fatal("recovered database did not contain the exported settings", err)
	}
	if settings, _, err := store.Load(); err != nil || settings != live {
		t.Fatal("the live database changed during recovery", err)
	}
}
