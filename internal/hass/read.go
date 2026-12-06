package hass

import (
	"appdgo/internal/model"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	maxReadBytes  = 8 << 20
	maxReadIDs    = 16
	maxReadWindow = 31 * 24 * time.Hour
)

type ReadOperation string

const (
	ListIntegrations   ReadOperation = "integrations"
	SearchEntities     ReadOperation = "entities"
	InspectIntegration ReadOperation = "integration"
	GetStates          ReadOperation = "states"
	GetHistory         ReadOperation = "history"
)

type ReadQuery struct {
	Operation   ReadOperation
	Query       string
	Integration string
	EntryID     string
	DeviceID    string
	Domains     []string
	Enabled     *bool
	Hidden      *bool
	EntityIDs   []string
	Start       time.Time
	End         time.Time
	Limit       int
	Offset      int
}

var ErrReadUpstream = errors.New("Home Assistant read failed")
var errReadCommandUnsupported = errors.New("Home Assistant WebSocket command is unsupported")

func Read(ctx context.Context, settings model.Settings, query ReadQuery) (any, error) {
	if err := query.validate(); err != nil {
		return nil, err
	}
	switch query.Operation {
	case GetStates:
		return readStates(ctx, settings, query.EntityIDs)
	case GetHistory:
		return readHistory(ctx, settings, query)
	case ListIntegrations, SearchEntities, InspectIntegration:
		connection, closeConn, err := open(ctx, settings, func(string) {})
		if err != nil {
			return nil, readError(ctx, err)
		}
		defer closeConn()
		return readInventory(ctx, settings, connection, query)
	default:
		return nil, errors.New("unknown Home Assistant read operation")
	}
}

func (q *ReadQuery) validate() error {
	maxLimit := 200
	if q.Operation == GetHistory {
		maxLimit = 500
	}
	if q.Limit < 0 || q.Limit > maxLimit || q.Offset < 0 {
		return fmt.Errorf("limit must be between 1 and %d and offset must be nonnegative", maxLimit)
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	if q.Operation == InspectIntegration && strings.TrimSpace(q.Integration) == "" && strings.TrimSpace(q.EntryID) == "" {
		return errors.New("provide an integration domain or config entry ID")
	}
	if q.Operation != GetStates && q.Operation != GetHistory {
		return nil
	}
	if len(q.EntityIDs) == 0 || len(q.EntityIDs) > maxReadIDs {
		return fmt.Errorf("provide between 1 and %d entity IDs", maxReadIDs)
	}
	for _, id := range q.EntityIDs {
		if !model.ValidEntity(id) {
			return errors.New("invalid Home Assistant entity ID")
		}
	}
	q.EntityIDs = slices.Clone(q.EntityIDs)
	slices.Sort(q.EntityIDs)
	q.EntityIDs = slices.Compact(q.EntityIDs)
	if q.Operation == GetHistory && (q.Start.IsZero() || !q.End.After(q.Start) || q.End.Sub(q.Start) > maxReadWindow) {
		return errors.New("provide an increasing history range of at most 31 days")
	}
	return nil
}

func readError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", ErrReadUpstream, err)
}

func readWS[T any](ctx context.Context, connection *websocket.Conn, id int, command string) (out T, err error) {
	if err = connection.WriteJSON(map[string]any{"id": id, "type": command}); err != nil {
		return out, readError(ctx, errors.New("could not send Home Assistant query"))
	}
	var frame Frame
	if err = connection.ReadJSON(&frame); err != nil || frame.ID != id || frame.Type != "result" {
		return out, readError(ctx, errors.New("could not read Home Assistant query result"))
	}
	if !frame.Success {
		switch frame.Error.Code {
		case "unauthorized", "not_allowed":
			err = fmt.Errorf("the saved HA account cannot read %s", command)
		case "unknown_command":
			err = fmt.Errorf("%w: %s", errReadCommandUnsupported, command)
		default:
			err = fmt.Errorf("HA rejected %s", command)
		}
		return out, readError(ctx, err)
	}
	if err = json.Unmarshal(frame.Result, &out); err != nil {
		return out, readError(ctx, fmt.Errorf("invalid response to %s", command))
	}
	return out, nil
}

var readHTTPClient = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func readHTTP[T any](ctx context.Context, settings model.Settings, path string) (out T, status int, err error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, settings.URL+path, nil)
	if err != nil {
		return out, 0, readError(ctx, errors.New("invalid Home Assistant read URL"))
	}
	request.Header.Set("Authorization", "Bearer "+settings.AccessToken)
	response, err := readHTTPClient.Do(request)
	if err != nil {
		return out, 0, readError(ctx, errors.New("could not reach Home Assistant"))
	}
	defer response.Body.Close()
	status = response.StatusCode
	if status != http.StatusOK {
		return out, status, readError(ctx, fmt.Errorf("Home Assistant returned HTTP %d", status))
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReadBytes+1))
	if err != nil || len(body) > maxReadBytes || json.Unmarshal(body, &out) != nil {
		return out, status, readError(ctx, errors.New("invalid or oversized Home Assistant read response"))
	}
	return out, status, nil
}

type readState struct {
	ID          string `json:"entity_id"`
	Value       string `json:"state"`
	LastChanged string `json:"last_changed"`
	LastUpdated string `json:"last_updated"`
	Attributes  struct {
		Name string `json:"friendly_name"`
		Unit string `json:"unit_of_measurement"`
	} `json:"attributes"`
}

type StateView struct {
	ID           string  `json:"entity_id"`
	Availability string  `json:"availability"`
	Value        *string `json:"state,omitempty"`
	Unit         string  `json:"unit,omitempty"`
	LastChanged  string  `json:"last_changed,omitempty"`
	LastUpdated  string  `json:"last_updated,omitempty"`
}

func stateView(id string, state readState, found bool) StateView {
	view := StateView{ID: id, Availability: "no_live_state"}
	if !found {
		return view
	}
	view.Availability = "available"
	if state.Value == "unknown" || state.Value == "unavailable" {
		view.Availability = state.Value
	}
	view.Value = &state.Value
	view.Unit = state.Attributes.Unit
	view.LastChanged, view.LastUpdated = state.LastChanged, state.LastUpdated
	return view
}

type StatesResult struct {
	States []StateView `json:"states"`
}

func readStates(ctx context.Context, settings model.Settings, ids []string) (StatesResult, error) {
	out := StatesResult{States: make([]StateView, 0, len(ids))}
	for _, id := range ids {
		state, status, err := readHTTP[readState](ctx, settings, "/api/states/"+url.PathEscape(id))
		if err != nil && status != http.StatusNotFound {
			return StatesResult{}, err
		}
		if status == http.StatusOK && state.ID != id {
			return StatesResult{}, readError(ctx, errors.New("Home Assistant returned an unexpected entity"))
		}
		out.States = append(out.States, stateView(id, state, status == http.StatusOK))
	}
	return out, nil
}

type HistoryRow struct {
	Value string `json:"state"`
	At    string `json:"at"`
}

type HistorySeries struct {
	ID   string       `json:"entity_id"`
	Rows []HistoryRow `json:"rows"`
}

type HistoryResult struct {
	Start time.Time       `json:"start"`
	End   time.Time       `json:"end"`
	Items []HistorySeries `json:"series"`
	Page
}

func readHistory(ctx context.Context, settings model.Settings, q ReadQuery) (HistoryResult, error) {
	query := url.Values{
		"filter_entity_id": {strings.Join(q.EntityIDs, ",")},
		"end_time":         {q.End.Format(time.RFC3339Nano)},
		"minimal_response": {""}, "no_attributes": {""},
		"significant_changes_only": {"0"}, "skip_initial_state": {""},
	}
	path := "/api/history/period/" + url.PathEscape(q.Start.Format(time.RFC3339Nano)) + "?" + query.Encode()
	groups, _, err := readHTTP[[][]readState](ctx, settings, path)
	if err != nil {
		return HistoryResult{}, err
	}
	byID := make(map[string][]HistoryRow, len(groups))
	for _, group := range groups {
		if len(group) == 0 || !slices.Contains(q.EntityIDs, group[0].ID) {
			continue
		}
		id := group[0].ID
		for _, row := range group {
			at := row.LastUpdated
			if at == "" {
				at = row.LastChanged
			}
			stamp, err := time.Parse(time.RFC3339Nano, at)
			if err != nil || (row.ID != "" && row.ID != id) {
				return HistoryResult{}, readError(ctx, errors.New("invalid Home Assistant history row"))
			}
			if !stamp.Before(q.Start) && !stamp.After(q.End) {
				byID[id] = append(byID[id], HistoryRow{Value: row.Value, At: at})
			}
		}
	}
	out := HistoryResult{Start: q.Start, End: q.End, Items: make([]HistorySeries, 0, len(q.EntityIDs))}
	for _, rows := range byID {
		out.Total += len(rows)
	}
	start, end := pageBounds(out.Total, q)
	out.Page = page(out.Total, end)
	position := 0
	for _, id := range q.EntityIDs {
		rows := byID[id]
		from, to := max(start-position, 0), min(end-position, len(rows))
		var selected = []HistoryRow{}
		if from < to {
			selected = rows[from:to]
		}
		out.Items = append(out.Items, HistorySeries{ID: id, Rows: selected})
		position += len(rows)
	}
	return out, nil
}

type Page struct {
	Total      int  `json:"total"`
	NextOffset *int `json:"next_offset,omitempty"`
	Truncated  bool `json:"truncated"`
}

func pageBounds(total int, q ReadQuery) (int, int) {
	start := min(total, q.Offset)
	return start, start + min(total-start, q.Limit)
}

func page(total, end int) Page {
	p := Page{Total: total, Truncated: end < total}
	if p.Truncated {
		p.NextOffset = &end
	}
	return p
}
