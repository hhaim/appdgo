package web

import (
	"appdgo"
	"appdgo/internal/hass"
	"appdgo/internal/storage"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

//go:embed static/*
var assets embed.FS

type Server struct {
	Runtime          *appdgo.Runtime
	DatabasePath     string
	AdminPassword    string
	AllowRemoteHosts bool
	ListenPort       string
	Profile          string
	SimulatorURL     string
}
type handler func(http.ResponseWriter, *http.Request) (any, error)

func (s *Server) profile() string {
	if s.Profile == "" {
		return "real"
	}
	return s.Profile
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerStateBackup(mux)
	wrap := func(code int, fn handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			r = r.WithContext(ctx)
			value, err := fn(w, r)
			if err != nil {
				s.writeError(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(value)
		}
	}
	s.registerHassReads(mux, wrap)
	snapshot := func(r *http.Request) (appdgo.Snapshot, error) { return s.Runtime.Snapshot(r.Context()) }
	mux.HandleFunc("GET /api/profile", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		profile := s.profile()
		value := map[string]string{"profile": profile}
		if profile == "sim" {
			value["simulator_url"] = s.SimulatorURL
		}
		return value, nil
	}))
	mux.HandleFunc("GET /api/snapshot", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) { return snapshot(r) }))
	mux.HandleFunc("GET /api/settings/runtime", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		snap, err := snapshot(r)
		return snap.Settings, err
	}))
	mux.HandleFunc("PUT /api/settings/runtime", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.SettingsInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveSettings(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/settings/runtime/test", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.SettingsInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.TestConnection(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/settings/mqtt", wrap(200, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.MQTTSettings(r.Context())
	}))
	mux.HandleFunc("PUT /api/settings/mqtt", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.MQTTSettingsInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveMQTTSettings(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/settings/mqtt/test", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.MQTTSettingsInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.TestMQTTConnection(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/runtime/status", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		snap, err := snapshot(r)
		return snap.Status, err
	}))
	mux.HandleFunc("POST /api/runtime/reconnect", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := s.Runtime.Reconnect(r.Context())
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/operations/{id}", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.Operation(r.Context(), r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/entities", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		snap, err := snapshot(r)
		return snap.Entities, err
	}))
	mux.HandleFunc("POST /api/entities", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var e appdgo.Entity
		if err := decode(w, r, &e); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveEntity(r.Context(), e)
		return operation(id), err
	}))
	mux.HandleFunc("DELETE /api/entities/{id}", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := s.Runtime.RemoveEntity(r.Context(), r.PathValue("id"))
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/entities/{id}/action", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Action string `json:"action"`
		}
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.Control(r.Context(), r.PathValue("id"), in.Action)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/entities/{id}/timer", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Seconds float64 `json:"seconds"`
		}
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		if in.Seconds < 0 || in.Seconds > 366*24*60*60 {
			return nil, errors.New("enter a relative delay between zero and 366 days")
		}
		return s.Runtime.ScheduleOff(r.Context(), r.PathValue("id"), time.Duration(in.Seconds*float64(time.Second)))
	}))
	mux.HandleFunc("DELETE /api/timers/{id}", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		err := s.Runtime.CancelRelativeTimer(r.Context(), appdgo.TimerHandle(r.PathValue("id")))
		return map[string]bool{"cancelled": err == nil}, err
	}))
	mux.HandleFunc("GET /api/apps", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		snap, err := snapshot(r)
		return snap.Apps, err
	}))
	mux.HandleFunc("GET /api/dashboards", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.Dashboards(r.Context())
	}))
	mux.HandleFunc("PUT /api/dashboards", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var input appdgo.DashboardLayoutInput
		if err := decode(w, r, &input); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveDashboardLayout(r.Context(), input)
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/app-types", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) { return s.Runtime.AppTypes(r.Context()) }))
	mux.HandleFunc("GET /api/app-instances", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) { return s.Runtime.AppInstances(r.Context()) }))
	mux.HandleFunc("GET /api/app-instances/export-bulk", s.exportAllInstancesYAML)
	mux.HandleFunc("GET /api/app-instances/{id}/export", s.exportInstanceYAML)
	mux.HandleFunc("POST /api/app-instances/import-preview", wrap(200, previewInstanceYAML))
	mux.HandleFunc("POST /api/app-instances/import-bulk/preview", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.importInstancesYAML(w, r, true)
	}))
	mux.HandleFunc("POST /api/app-instances/import-bulk", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.importInstancesYAML(w, r, false)
	}))
	mux.HandleFunc("POST /api/app-instances", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.InstanceInput
		var err error
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType == instanceYAMLType {
			doc, decodeErr := decodeInstanceYAML(w, r)
			if decodeErr != nil {
				return nil, decodeErr
			}
			in, err = doc.input()
		} else {
			err = decode(w, r, &in)
		}
		if err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveInstance(r.Context(), in, true)
		return operation(id), err
	}))
	mux.HandleFunc("PUT /api/app-instances/{id}", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.InstanceInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		if in.ID != "" && in.ID != r.PathValue("id") {
			return nil, errors.New("instance ID does not match URL")
		}
		in.ID = r.PathValue("id")
		id, err := s.Runtime.SaveInstance(r.Context(), in, false)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/app-instances/{id}/restart", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			ExpectedRevision int64 `json:"expected_revision"`
		}
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.RestartInstance(r.Context(), r.PathValue("id"), in.ExpectedRevision)
		return operation(id), err
	}))
	mux.HandleFunc("DELETE /api/app-instances/{id}", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		revision, err := strconv.ParseInt(r.URL.Query().Get("expected_revision"), 10, 64)
		if err != nil || revision < 1 {
			return nil, errors.New("expected_revision is required")
		}
		id, err := s.Runtime.DeleteInstance(r.Context(), r.PathValue("id"), revision)
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/counters", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.Counters(r.Context(), r.URL.Query().Get("app"), r.URL.Query().Get("meta") == "1", r.URL.Query().Get("zero") != "0")
	}))
	mux.HandleFunc("GET /api/apps/{app}/counters", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.Counters(r.Context(), r.PathValue("app"), r.URL.Query().Get("meta") == "1", r.URL.Query().Get("zero") != "0")
	}))
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		text, err := s.Runtime.Metrics(ctx)
		if err != nil {
			s.writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.Write([]byte(text))
	})
	mux.HandleFunc("GET /api/settings/pagefire", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.PageFireSettings(r.Context())
	}))
	mux.HandleFunc("PUT /api/settings/pagefire", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.PageFireInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SavePageFireSettings(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/settings/pagefire/test", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := s.Runtime.TestPageFire(r.Context())
		return operation(id), err
	}))
	mux.HandleFunc("GET /api/settings/frigate", wrap(200, func(w http.ResponseWriter, r *http.Request) (any, error) {
		return s.Runtime.FrigateSettings(r.Context())
	}))
	mux.HandleFunc("PUT /api/settings/frigate", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in appdgo.FrigateInput
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.SaveFrigateSettings(r.Context(), in)
		return operation(id), err
	}))
	mux.HandleFunc("POST /api/settings/frigate/test", wrap(202, func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			URL string `json:"url"`
		}
		if err := decode(w, r, &in); err != nil {
			return nil, err
		}
		id, err := s.Runtime.TestFrigateConnection(r.Context(), in.URL)
		return operation(id), err
	}))
	mux.HandleFunc("/api/apps/{app}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			s.writeError(w, errors.New("app request exceeds 64 KiB"))
			return
		}
		response, err := s.Runtime.RequestApp(ctx, r.PathValue("app"), appdgo.AppRequest{Method: r.Method, Path: r.PathValue("path"), Body: body})
		if err != nil {
			s.writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(response.Status)
		w.Write(response.Body)
	})
	mux.HandleFunc("GET /apps/{app}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		assets, err := s.Runtime.AppUX(ctx, r.PathValue("app"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		prefix := "/apps/" + r.PathValue("app") + "/"
		http.StripPrefix(prefix, http.FileServer(http.FS(assets))).ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /dashboards/{app}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		id := r.PathValue("app")
		assets, err := s.Runtime.DashboardAssets(ctx, id)
		if err != nil {
			s.writeError(w, err)
			return
		}
		p := w.Header().Get("Content-Security-Policy")
		w.Header().Set("Content-Security-Policy", strings.Replace(p, "frame-ancestors 'none'", "frame-ancestors 'self'", 1))
		http.StripPrefix("/dashboards/"+id+"/", http.FileServer(http.FS(assets))).ServeHTTP(w, r)
	})
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		b, _ := assets.ReadFile("static/index.html")
		w.Write(b)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && (r.Method == "GET" || r.Method == "HEAD") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if r.Method == "GET" {
				w.Write([]byte(`{"status":"ok"}`))
			}
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if s.AdminPassword != "" {
			user, password, ok := r.BasicAuth()
			got, want := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(s.AdminPassword))
			if !ok || user != "admin" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="AppDGo", charset="UTF-8"`)
				http.Error(w, "authentication required", 401)
				return
			}
		} else if !s.AllowRemoteHosts {
			host, port, err := net.SplitHostPort(r.Host)
			if err != nil || (s.ListenPort != "" && port != s.ListenPort) || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
				http.Error(w, "unrecognized local host", 403)
				return
			}
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if r.Header.Get("X-AppdGo") != "1" {
				http.Error(w, "X-AppdGo request header required", 403)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				u, err := url.Parse(origin)
				if err != nil || u.Host != r.Host {
					http.Error(w, "cross-origin request rejected", 403)
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}
func operation(id string) map[string]string { return map[string]string{"operation_id": id} }
func decode(w http.ResponseWriter, r *http.Request, out any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return errors.New("invalid JSON request")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("request must contain one JSON object")
	}
	return nil
}
func (s *Server) writeError(w http.ResponseWriter, err error) {
	status := 422
	switch {
	case errors.Is(err, appdgo.ErrNotFound):
		status = 404
	case errors.Is(err, storage.ErrConflict):
		status = 409
	case errors.Is(err, appdgo.ErrBusy), errors.Is(err, appdgo.ErrNotReady), errors.Is(err, appdgo.ErrStopped):
		status = 503
	case errors.Is(err, context.DeadlineExceeded):
		status = 504
	case errors.Is(err, hass.ErrReadUpstream):
		status = 502
	}
	writeJSONError(w, status, err.Error())
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
