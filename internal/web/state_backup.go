package web

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"time"

	"appdgo/internal/storage"
)

const maxStateBackupUpload = 32 << 20

func (s *Server) registerStateBackup(mux *http.ServeMux) {
	var busy atomic.Bool
	run := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.DatabasePath == "" {
				writeJSONError(w, http.StatusServiceUnavailable, "SQLite backup is unavailable")
				return
			}
			if !busy.CompareAndSwap(false, true) {
				writeJSONError(w, http.StatusServiceUnavailable, "Another backup or restore is in progress")
				return
			}
			defer busy.Store(false)
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			defer cancel()
			fn(w, r.WithContext(ctx))
		}
	}
	mux.HandleFunc("POST /api/state/export", run(s.exportState))
	mux.HandleFunc("POST /api/state/import", run(s.importState))
}

func (s *Server) exportState(w http.ResponseWriter, r *http.Request) {
	profile := s.profile()
	backup, err := storage.ReadStateBackup(r.Context(), s.DatabasePath, filepath.Dir(s.DatabasePath), profile)
	if err != nil {
		writeStateBackupError(w, err)
		return
	}
	filename := fmt.Sprintf("appdgo-%s-%s.backup.json", profile, time.Now().UTC().Format("20060102T150405Z"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Write(backup)
}

func (s *Server) importState(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" && contentType != "application/octet-stream" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "Upload the original JSON backup file")
		return
	}
	if r.ContentLength > maxStateBackupUpload {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "Backup file exceeds 32 MiB")
		return
	}
	backup, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxStateBackupUpload))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "Backup file exceeds 32 MiB")
		} else {
			writeJSONError(w, http.StatusBadRequest, "Could not read the backup upload")
		}
		return
	}
	databasePath, err := filepath.Abs(s.DatabasePath)
	if err != nil {
		writeStateBackupError(w, err)
		return
	}
	profile := s.profile()
	recovered := filepath.Join(filepath.Dir(databasePath), "appdgo-"+profile+"-recovered-"+rand.Text()+".sqlite")
	if err := storage.RestoreState(r.Context(), backup, recovered, profile); err != nil {
		writeStateBackupError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]string{"database_path": recovered})
}

func writeStateBackupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrInvalidBackup):
		writeJSONError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeJSONError(w, http.StatusGatewayTimeout, "SQLite backup operation timed out")
	default:
		writeJSONError(w, http.StatusInternalServerError, "Could not read or write the SQLite backup")
	}
}
