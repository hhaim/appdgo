package alarm

import (
	"appdgo"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

//go:embed dashboard/sample.json
var sampleSnapshot []byte

func previewHTTP(_ *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	return appdgo.JSONResponse(http.StatusOK, json.RawMessage(sampleSnapshot))
}

type zoneChange struct {
	at    time.Time
	state string
}

func (a *alarmApp) recordZone(c *appdgo.AppContext, zone string, now time.Time) {
	state := "off"
	for _, entity := range a.cfg.Zones[zone].PIRs {
		switch value(c, entity) {
		case "off":
		case "on":
			state = "on"
		default:
			if state != "on" {
				state = "unavailable"
			}
		}
	}
	changes := a.history[zone]
	if len(changes) > 0 && changes[len(changes)-1].state == state {
		return
	}
	if len(changes) == 1024 {
		copy(changes, changes[1:])
		changes = changes[:len(changes)-1]
	}
	a.history[zone] = append(changes, zoneChange{at: now, state: state})
}

type dashboardStatus struct {
	AsOf          string             `json:"as_of"`
	Live          bool               `json:"live"`
	Armed         bool               `json:"armed"`
	Mode          alarmMode          `json:"mode"`
	Period        string             `json:"period"`
	Level         int                `json:"level"`
	Phase         string             `json:"phase"`
	ShabbatPaused bool               `json:"shabbat_paused"`
	LastError     string             `json:"last_error,omitempty"`
	Decision      *alarmDecision     `json:"decision"`
	Trigger       []zoneMotion       `json:"trigger"`
	Zones         []dashboardZone    `json:"zones"`
	Deadline      *dashboardDeadline `json:"deadline,omitempty"`
	Step          *dashboardStep     `json:"step,omitempty"`
}

type dashboardZone struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Changes [][3]any `json:"changes"`
}

type dashboardDeadline struct {
	Label            string `json:"label"`
	Time             string `json:"time"`
	RemainingSeconds int64  `json:"remaining_seconds"`
}

type dashboardStep struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

func (a *alarmApp) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "status" && request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, _ := c.Now()
	status := dashboardStatus{
		AsOf: now.Format(time.TimeOnly), Live: true, Armed: a.isArmed(), Mode: a.mode,
		Period: "Day", Trigger: append([]zoneMotion{}, a.path...), Decision: a.decision,
		ShabbatPaused: !a.automaticAllowed(c), LastError: a.lastError, Phase: "idle",
	}
	if a.inNight(now) {
		status.Period = "Night"
	}
	if a.decision != nil {
		status.Level = a.decision.Level
		status.Step = &dashboardStep{ID: fmt.Sprintf("s%d", len(a.path)), Label: a.decision.Reason}
	}
	if status.ShabbatPaused {
		status.Phase = "paused"
	}
	if !a.stateLoaded || (a.mode == disarmed && !a.readyToArm(c)) {
		status.Phase = "waiting_for_inputs"
	}
	if a.alert != alertIdle {
		status.Phase = string(a.alert)
	}
	if a.mode == masked {
		status.Phase = "masked"
	}
	if info, err := a.alertTimer.Info(c); err == nil {
		labels := map[alertPhase]string{alertDelay: "Bell starts at", alertBell: "Bell ends at", alertIncident: "Siren ends at"}
		status.Deadline = deadline(now, info.Deadline, labels[a.alert])
	} else if !a.evaluateAt.IsZero() {
		label := "Arming qualification at"
		if a.mode == masked {
			label = "Mask expires at"
		} else if a.isArmed() {
			label = "Path resets at"
		}
		status.Deadline = deadline(now, a.evaluateAt, label)
	}
	if request.Path == "dashboard-status" {
		for _, id := range a.cfg.zoneIDs {
			zone := dashboardZone{ID: id, Name: a.cfg.Zones[id].Name}
			for i, change := range a.history[id] {
				// Keep the last observation before the day window to seed its state.
				if next := i + 1; next < len(a.history[id]) && now.Sub(a.history[id][next].at) > 24*time.Hour {
					continue
				}
				zone.Changes = append(zone.Changes, [3]any{
					change.at.In(now.Location()).Format(time.TimeOnly), change.state, int64(now.Sub(change.at).Seconds()),
				})
			}
			status.Zones = append(status.Zones, zone)
		}
	}
	return appdgo.JSONResponse(http.StatusOK, status)
}

func deadline(now, at time.Time, label string) *dashboardDeadline {
	remaining := max(int64(0), int64((at.Sub(now)+time.Second-1)/time.Second))
	return &dashboardDeadline{Label: label, Time: at.In(now.Location()).Format(time.TimeOnly), RemainingSeconds: remaining}
}
