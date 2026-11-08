// Package hass owns websocket I/O only. Command IDs, cache, timeouts, heartbeat,
// reconnection policy and all application callbacks belong to the G1 runtime.
package hass

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"appdgo/internal/model"
	"github.com/gorilla/websocket"
)

type Frame struct {
	ID      int             `json:"id"`
	Type    string          `json:"type"`
	Success bool            `json:"success"`
	Version string          `json:"ha_version"`
	Result  json.RawMessage `json:"result"`
	Event   json.RawMessage `json:"event"`
	Error   struct {
		Code string `json:"code"`
	} `json:"error"`
}
type Command struct {
	Epoch     uint64
	Operation string
	Context   context.Context
	ID        int
	Message   map[string]any
}
type Event struct {
	Generation uint64
	Session    uint64
	Kind       string
	Frame      Frame
	ID         int
	Error      string
	Operation  string
}
type Sink func(Event) bool

func endpoint(base string) string {
	u, _ := url.Parse(base)
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/websocket"
	u.RawPath = ""
	return u.String()
}

func open(ctx context.Context, s model.Settings, phase func(string)) (*websocket.Conn, func(), error) {
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	c, resp, err := dialer.DialContext(ctx, endpoint(s.URL), nil)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return nil, nil, errors.New("cannot connect to Home Assistant websocket (check URL, network and TLS)")
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	fail := func(err error) (*websocket.Conn, func(), error) { stop(); c.Close(); return nil, nil, err }
	c.SetReadLimit(8 << 20)
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	phase("authenticating")
	var f Frame
	if err = c.ReadJSON(&f); err != nil || f.Type != "auth_required" {
		return fail(errors.New("Home Assistant authentication handshake failed"))
	}
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err = c.WriteJSON(map[string]any{"type": "auth", "access_token": s.AccessToken}); err != nil {
		return fail(errors.New("cannot send Home Assistant authentication"))
	}
	if err = c.ReadJSON(&f); err != nil {
		return fail(errors.New("Home Assistant authentication response failed"))
	}
	if f.Type == "auth_invalid" {
		return fail(ErrAuth)
	}
	if f.Type != "auth_ok" {
		return fail(errors.New("unexpected Home Assistant authentication response"))
	}
	c.SetReadDeadline(time.Time{})
	phase("authenticated:" + f.Version)
	return c, func() { stop(); c.Close() }, nil
}

var ErrAuth = errors.New("Home Assistant rejected the access token")

// Run handles one session. Closing ctx closes the socket and joins its reader.
// It never retries commands or runs application code.
func Run(ctx context.Context, s model.Settings, generation, session uint64, commands <-chan Command, events chan<- Event) {
	emit := func(kind string, frame Frame, id int, err string) bool {
		select {
		case events <- Event{Generation: generation, Session: session, Kind: kind, Frame: frame, ID: id, Error: err}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	release := func(cmd Command) {
		if cmd.Operation == "" {
			return
		}
		select {
		case events <- Event{Generation: generation, Session: session, Kind: "released", Operation: cmd.Operation}:
		case <-ctx.Done():
			// G1 releases all leases for this terminated session separately.
		}
	}
	defer func() {
		for {
			select {
			case cmd := <-commands:
				release(cmd)
			default:
				return
			}
		}
	}()
	phase := func(p string) {
		if strings.HasPrefix(p, "authenticated:") {
			emit("authenticated", Frame{Version: strings.TrimPrefix(p, "authenticated:")}, 0, "")
		} else {
			emit(p, Frame{}, 0, "")
		}
	}
	phase("connecting")
	c, closeConn, err := open(ctx, s, phase)
	if err != nil {
		kind := "disconnected"
		if errors.Is(err, ErrAuth) {
			kind = "auth_error"
		}
		emit(kind, Frame{}, 0, err.Error())
		return
	}
	defer closeConn()
	readCh := make(chan Frame, 64)
	readErr := make(chan error, 1)
	readerDone := make(chan struct{})
	readerCtx, cancelReader := context.WithCancel(ctx)
	go func() {
		defer close(readerDone)
		for {
			var f Frame
			if err := c.ReadJSON(&f); err != nil {
				select {
				case readErr <- err:
				default:
				}
				return
			}
			select {
			case readCh <- f:
			case <-readerCtx.Done():
				return
			}
		}
	}()
	defer func() { cancelReader(); closeConn(); <-readerDone }()
	send := func(cmd Command) bool {
		defer release(cmd)
		if cmd.Context != nil && cmd.Context.Err() != nil {
			return true
		}
		if !emit("sending", Frame{}, cmd.ID, "") {
			return false
		}
		c.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := c.WriteJSON(cmd.Message); err != nil {
			emit("disconnected", Frame{}, 0, "Home Assistant websocket write failed; command outcome may be unknown")
			return false
		}
		return emit("sent", Frame{}, cmd.ID, "")
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-readErr:
			emit("disconnected", Frame{}, 0, "Home Assistant websocket disconnected")
			return
		case frame := <-readCh:
			if !emit("frame", frame, 0, "") {
				return
			}
		case cmd := <-commands:
			if !send(cmd) {
				return
			}
		}
	}
}

// Probe tests a draft using a separate short-lived connection and no actions.
func Probe(ctx context.Context, s model.Settings) error {
	c, closeConn, err := open(ctx, s, func(string) {})
	if err != nil {
		return err
	}
	defer closeConn()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err = c.WriteJSON(map[string]any{"id": 1, "type": "ping"}); err != nil {
		return errors.New("connection test ping failed")
	}
	var f Frame
	if err = c.ReadJSON(&f); err != nil {
		return errors.New("connection test pong timed out")
	}
	if f.Type != "pong" || f.ID != 1 {
		return fmt.Errorf("unexpected connection test response")
	}
	return nil
}
