package generalmonitornotification

import (
	"appdgo"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

type routeView struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	Opening  deliveryStatus `json:"opening,omitempty"`
	Recovery deliveryStatus `json:"recovery,omitempty"`
	Previous bool           `json:"previous,omitempty"`
}

type evaluationView struct {
	Rule        string      `json:"rule"`
	Label       string      `json:"label"`
	Entity      string      `json:"entity"`
	Category    string      `json:"category"`
	Priority    string      `json:"priority"`
	Value       string      `json:"value"`
	Operator    string      `json:"operator"`
	Threshold   string      `json:"threshold"`
	Unit        string      `json:"unit,omitempty"`
	ForSeconds  int         `json:"for_seconds"`
	Phase       phase       `json:"phase"`
	Unavailable string      `json:"unavailable,omitempty"`
	Deadline    time.Time   `json:"deadline,omitzero"`
	OpenedAt    time.Time   `json:"opened_at,omitzero"`
	NextSample  time.Time   `json:"next_sample,omitzero"`
	Routes      []routeView `json:"routes"`
}

func (a *monitor) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, err := c.Now()
	if err != nil {
		return appdgo.AppResponse{}, err
	}
	a.prune(now)
	view := struct {
		Status      string           `json:"status"`
		Open        int              `json:"open"`
		Weekly      int              `json:"weekly"`
		Unavailable int              `json:"unavailable"`
		Timezone    string           `json:"timezone"`
		Observed    time.Time        `json:"observed"`
		Rules       []evaluationView `json:"rules"`
		Recent      []*episode       `json:"recent"`
	}{Status: "all_clear", Timezone: now.Location().String(), Observed: now, Recent: a.recent}
	checking, deliveryPending := false, false
	for _, count := range a.days {
		view.Weekly += count
	}
	for _, e := range a.evaluations {
		state, _ := c.GetState(e.entity)
		row := evaluationView{
			Rule: e.rule.ID, Entity: e.entity, Label: limitText(e.rule.Label, 80), Category: e.rule.Category, Priority: e.rule.Priority,
			Value: e.reading(state), Operator: e.rule.Operator, Threshold: limitText(e.rule.thresholdText, 80), Unit: limitText(e.rule.Unit, 24),
			ForSeconds: e.rule.ForSeconds, Phase: e.phase(), Unavailable: e.unavailable,
		}
		if e.active != nil {
			view.Open++
			row.OpenedAt = e.active.Started
		}
		if e.unavailable != "" {
			view.Unavailable++
		}
		if !e.since.IsZero() {
			row.Deadline = e.since.Add(e.rule.hold)
		}
		if e.sampler != nil {
			row.NextSample = e.sampler.next
		}
		checking = checking || row.Phase == qualifying || row.Phase == waitingSample
		for _, b := range e.routes {
			route := routeView{ID: b.route.ID, Type: b.route.Type}
			if b.pending != nil {
				route.Previous = true
			}
			ep := b.pending
			if ep == nil {
				ep = e.active
			}
			d := b.last
			if ep != nil {
				d = ep.Deliveries[b.route.ID]
			}
			if d != nil {
				route.Opening, route.Recovery = d.Opening.Status, d.Recovery.Status
				deliveryPending = deliveryPending || d.unsettled()
			}
			row.Routes = append(row.Routes, route)
		}
		view.Rules = append(view.Rules, row)
	}
	switch {
	case view.Open > 0:
		view.Status = "issues"
	case view.Unavailable > 0:
		view.Status = "unknown"
	case deliveryPending:
		view.Status = "delivery_pending"
	case checking:
		view.Status = "checking"
	}
	body, err := encodeJSON(view)
	return appdgo.AppResponse{Status: http.StatusOK, Body: body}, err
}

func (d *delivery) unsettled() bool {
	if d.Recovery.Status != "" {
		return d.Recovery.unsettled()
	}
	return d.Opening.unsettled()
}

type savedEvaluation struct {
	Active  string               `json:"active,omitempty"`
	Pending map[string]string    `json:"pending,omitempty"`
	Last    map[string]*delivery `json:"last,omitempty"`
}

type checkpoint struct {
	Days        map[string]int      `json:"days"`
	Recent      []string            `json:"recent"`
	Episodes    map[string]*episode `json:"episodes"`
	Evaluations []savedEvaluation   `json:"evaluations"`
}

func (a *monitor) checkpoint(now time.Time) (json.RawMessage, error) {
	a.prune(now)
	state := checkpoint{Days: a.days, Episodes: make(map[string]*episode)}
	remember := func(row *episode) string {
		if row == nil {
			return ""
		}
		state.Episodes[row.ID] = row
		return row.ID
	}
	for _, row := range a.recent {
		state.Recent = append(state.Recent, remember(row))
	}
	for _, e := range a.evaluations {
		saved := savedEvaluation{Active: remember(e.active), Pending: make(map[string]string), Last: make(map[string]*delivery)}
		for _, b := range e.routes {
			if b.pending != nil {
				saved.Pending[b.route.ID] = remember(b.pending)
			}
			if b.last != nil && b.last.unsettled() {
				saved.Last[b.route.ID] = b.last
			}
		}
		state.Evaluations = append(state.Evaluations, saved)
	}
	return encodeJSON(state)
}

func encodeJSON(value any) (json.RawMessage, error) {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	// These payloads are JSON, and dashboard values are rendered as text.
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return body.Bytes(), err
}

func (a *monitor) restore(now, _ time.Time, payload json.RawMessage) error {
	var state checkpoint
	if err := json.Unmarshal(payload, &state); err != nil {
		return err
	}
	if len(state.Evaluations) != len(a.evaluations) || len(state.Recent) > 5 || len(state.Days) > 7 {
		return fmt.Errorf("incompatible general monitor checkpoint")
	}
	for _, id := range state.Recent {
		if state.Episodes[id] == nil {
			return fmt.Errorf("missing general monitor history episode")
		}
	}
	for i, saved := range state.Evaluations {
		for _, b := range a.evaluations[i].routes {
			for _, id := range []string{saved.Active, saved.Pending[b.route.ID]} {
				if id != "" && (state.Episodes[id] == nil || state.Episodes[id].Deliveries[b.route.ID] == nil) {
					return fmt.Errorf("missing general monitor delivery checkpoint")
				}
			}
		}
		if saved.Active != "" && state.Episodes[saved.Active] == nil {
			return fmt.Errorf("missing general monitor active episode")
		}
	}
	if state.Days != nil {
		a.days = state.Days
	}
	for _, id := range state.Recent {
		a.recent = append(a.recent, state.Episodes[id])
	}
	for i, saved := range state.Evaluations {
		e := a.evaluations[i]
		e.active = state.Episodes[saved.Active]
		if e.active != nil {
			e.active.ObservationGap = true
		}
		for _, b := range e.routes {
			b.pending = state.Episodes[saved.Pending[b.route.ID]]
			b.last = saved.Last[b.route.ID]
			for _, row := range []*episode{e.active, b.pending} {
				if row == nil {
					continue
				}
				d := row.Deliveries[b.route.ID]
				for _, n := range []*notification{&d.Opening, &d.Recovery} {
					if n.Status == sending {
						n.Possible = true
						n.Status = outcomeUnknown
						n.Error = "receipt interrupted by restart"
						if b.route.Type == "pagefire" {
							n.Status = retrying
						}
					}
				}
			}
		}
	}
	a.prune(now)
	return nil
}
