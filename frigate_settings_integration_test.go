package appdgo_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/internal/testsupport"
)

func TestFrigateProbeTimeoutAllowsNextProbe(t *testing.T) {
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "frigate.sqlite"))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if requests.Add(1) == 1 {
			select {
			case <-req.Context().Done():
			case <-ctx.Done():
			}
			return
		}
		_, _ = io.WriteString(w, "0.18.0-test")
	}))
	defer server.Close()

	id, err := r.TestFrigateConnection(ctx, server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.TestFrigateConnection(ctx, server.URL); !errors.Is(err, appdgo.ErrBusy) {
		t.Fatalf("overlapping probe error = %v, want ErrBusy", err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "failed" || !strings.Contains(op.Error, "timed out") {
		t.Fatalf("timed-out probe result = %+v", op)
	}
	id, err = r.TestFrigateConnection(ctx, server.URL)
	if err != nil {
		t.Fatalf("probe admission after timeout: %v", err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("second probe result = %+v", op)
	}
}

func TestFrigateSettingsPersistAndKeepTelegramTokenWriteOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "frigate.sqlite")
	r, stop := testsupport.StartRuntime(t, path)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/api/version" || req.Header.Get("Authorization") != "" {
			t.Error("unexpected Frigate connection test request")
		}
		_, _ = io.WriteString(w, "0.18.0-test")
	}))
	defer server.Close()
	id, err := r.TestFrigateConnection(t.Context(), server.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("Frigate connection test failed: %+v", op)
	}
	before, err := r.FrigateSettings(t.Context())
	if err != nil || before.Revision != 0 {
		t.Fatalf("test changed settings: %+v, %v", before, err)
	}
	token := "12345:synthetic-test-secret"
	id, err = r.SaveFrigateSettings(t.Context(), appdgo.FrigateInput{
		URL: server.URL + "/", TelegramChat: "-123456", TelegramToken: &token,
	})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("Frigate save failed: %+v", op)
	}
	stop()
	r, _ = testsupport.StartRuntime(t, path)
	saved, err := r.FrigateSettings(t.Context())
	if err != nil || saved.Revision != 1 || saved.URL != server.URL || saved.TelegramChat != "-123456" || !saved.TelegramTokenConfigured {
		t.Fatalf("settings were not restored: %+v, %v", saved, err)
	}
	encoded, err := json.Marshal(saved)
	if err != nil || strings.Contains(string(encoded), token) {
		t.Fatal("Frigate settings read exposed the Telegram token")
	}
	if _, err := r.SaveFrigateSettings(t.Context(), appdgo.FrigateInput{URL: server.URL}); err == nil {
		t.Fatal("accepted an obsolete Frigate settings revision")
	}
}
