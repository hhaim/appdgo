package testsupport

import (
	"appdgo/internal/hasssim"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Simulator runs the standalone Home Assistant simulator on loopback.
type Simulator struct {
	URL, Token string
	t          *testing.T
	peer       *hasssim.Server
	client     *http.Client
}

func NewSimulator(t *testing.T) *Simulator {
	t.Helper()
	const token = "test-hass-simulator-token"
	peer, err := hasssim.New("", token)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(peer.Handler())
	t.Cleanup(func() {
		peer.Close()
		server.Close()
	})
	return &Simulator{URL: server.URL, Token: token, t: t, peer: peer, client: server.Client()}
}

func (s *Simulator) DisconnectClients() { s.peer.Close() }

func (s *Simulator) SetState(ctx context.Context, entity, value string) {
	s.t.Helper()
	s.Post(ctx, "/sim/states/"+url.PathEscape(entity), map[string]string{"state": value})
}

func (s *Simulator) Post(ctx context.Context, path string, payload any) {
	s.t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		s.t.Fatalf("encode simulator request to %s: %v", path, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.URL+path, bytes.NewReader(body))
	if err != nil {
		s.t.Fatalf("build simulator request to %s: %v", path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hass-Sim", "1")
	res, err := s.client.Do(req)
	if err != nil {
		s.t.Fatalf("send simulator request to %s: %v", path, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		s.t.Fatalf("simulator request to %s: %s", path, res.Status)
	}
}
