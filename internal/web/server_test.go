package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"appdgo"
)

func TestAPIRequiresAuthenticationAndSameOriginMutations(t *testing.T) {
	r, err := appdgo.New(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	defer func() { cancel(); <-r.Done() }()
	handler := (&Server{Runtime: r, AdminPassword: "admin-secret"}).Handler()
	request := func(method, path, body, origin, header string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost:8080"+path, strings.NewReader(body))
		if auth {
			req.SetBasicAuth("admin", "admin-secret")
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if header != "" {
			req.Header.Set("X-AppdGo", header)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}
	if w := request("GET", "/api/settings/runtime", "", "", "", false); w.Code != 401 {
		t.Fatal("unauthenticated request accepted")
	}
	if w := request("HEAD", "/healthz", "", "", "", false); w.Code != 200 {
		t.Fatal("process health must work before configuration/login")
	}
	if w := request("POST", "/api/entities", `{"entity_id":"light.test"}`, "", "", true); w.Code != 403 {
		t.Fatal("missing mutation header accepted")
	}
	if w := request("POST", "/api/entities", `{"entity_id":"light.test"}`, "http://evil.example", "1", true); w.Code != 403 {
		t.Fatal("cross-origin mutation accepted")
	}
	if w := request("POST", "/api/entities", `{"entity_id":"light.test"}`, "http://localhost:8080", "1", true); w.Code != 202 {
		t.Fatalf("entity admission: %d %s", w.Code, w.Body.String())
	}
	if w := request("GET", "/", "", "", "", true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "AppDGo") {
		t.Fatal("embedded UI unavailable")
	}
	if w := request("GET", "/static/styles.css", "", "", "", true); w.Code != 200 || !strings.Contains(w.Body.String(), "--accent") {
		t.Fatal("copied stylesheet unavailable")
	}
	local := (&Server{Runtime: r, ListenPort: "8080"}).Handler()
	req := httptest.NewRequest("GET", "http://attacker.example:8080/api/settings/runtime", nil)
	w := httptest.NewRecorder()
	local.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("local DNS-rebinding host accepted")
	}
	container := (&Server{Runtime: r}).Handler()
	req = httptest.NewRequest("GET", "http://127.0.0.1:8085/api/settings/runtime", nil)
	w = httptest.NewRecorder()
	container.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatal("localhost Docker port mapping rejected")
	}

	remote := (&Server{Runtime: r, ListenPort: "8080", AllowRemoteHosts: true}).Handler()
	req = httptest.NewRequest(http.MethodGet, "http://appdgo.example.test:18084/", nil)
	w = httptest.NewRecorder()
	remote.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "AppDGo") {
		t.Fatalf("passwordless LAN UI: %d %s", w.Code, w.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "http://appdgo.example.test:18084/api/entities", strings.NewReader(`{"entity_id":"light.remote"}`))
	req.Header.Set("X-AppdGo", "1")
	req.Header.Set("Origin", "http://elsewhere.example")
	w = httptest.NewRecorder()
	remote.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin passwordless mutation: %d %s", w.Code, w.Body.String())
	}
}
