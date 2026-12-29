package alarm

import (
	"appdgo"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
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
	At    time.Time `json:"at"`
	State string    `json:"state"`
}

const zoneHistoryWindow = 24 * time.Hour
const presenceHistoryWindow = 6 * time.Hour
const zoneHistoryLimit = 1024

type historySnapshot struct {
	Zones          map[string][]zoneChange `json:"zones"`
	Events         []historyEvent          `json:"events,omitempty"`
	Presence       []presenceChange        `json:"presence,omitempty"`
	PresenceSource []string                `json:"presence_source,omitempty"`
}

func zoneWindow(changes []zoneChange, start time.Time) []zoneChange {
	i := sort.Search(len(changes), func(i int) bool { return changes[i].At.After(start) })
	return changes[max(0, i-1):]
}

func (a *alarmApp) snapshotHistory(now time.Time) (json.RawMessage, error) {
	start := now.Add(-zoneHistoryWindow)
	history := historySnapshot{
		Zones:          make(map[string][]zoneChange, len(a.history)),
		Events:         a.historyForCheckpoint(start),
		Presence:       presenceWindow(a.presenceHistory, now.Add(-presenceHistoryWindow)),
		PresenceSource: a.presenceSource(),
	}
	for zone, changes := range a.history {
		history.Zones[zone] = zoneWindow(changes, start)
	}
	for {
		payload, err := json.Marshal(history)
		if err != nil || len(payload) <= appdgo.MaxDashboardHistoryBytes {
			return payload, err
		}
		trimmed := false
		for zone, changes := range history.Zones {
			if len(changes) > 1 {
				history.Zones[zone] = changes[len(changes)/2:]
				trimmed = true
			}
		}
		if !trimmed {
			if len(history.Presence) > len(history.Events) {
				history.Presence = history.Presence[max(1, len(history.Presence)/2):]
			} else if len(history.Events) > 0 {
				history.Events = history.Events[max(1, len(history.Events)/2):]
			} else {
				return payload, nil
			}
		}
	}
}

func (a *alarmApp) restoreHistory(now, capturedAt time.Time, payload json.RawMessage) error {
	start := now.Add(-zoneHistoryWindow)
	var history historySnapshot
	if err := json.Unmarshal(payload, &history); err != nil || history.Zones == nil {
		// Before alarm event history, the payload held only the zone map.
		history = historySnapshot{}
		if err := json.Unmarshal(payload, &history.Zones); err != nil {
			return err
		}
	}
	a.historyEvents = history.Events[max(0, len(history.Events)-alarmHistoryLimit):]
	if capturedAt.Before(now) && len(a.historyEvents) > 0 {
		a.recordSharedMode(nil, capturedAt, modeNoData, "")
	}
	if !capturedAt.After(start) {
		return nil
	}
	for _, zone := range a.cfg.zoneIDs {
		a.history[zone] = zoneWindow(history.Zones[zone], start)
		if capturedAt.Before(now) && len(a.history[zone]) > 0 {
			a.addZoneChange(zone, capturedAt, "no data")
		}
	}
	if slices.Equal(history.PresenceSource, a.presenceSource()) {
		presenceStart := now.Add(-presenceHistoryWindow)
		if capturedAt.After(presenceStart) {
			a.presenceHistory = presenceWindow(history.Presence, presenceStart)
		}
		if capturedAt.Before(now) && len(a.presenceHistory) > 0 {
			a.addPresenceChange(presenceChange{At: capturedAt, State: "no data"})
		}
	}
	return nil
}

func (a *alarmApp) presenceSource() []string {
	return append([]string{a.cfg.Policy.Household}, a.cfg.Policy.People...)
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
	if a.addZoneChange(zone, now, state) {
		_ = c.CheckpointDashboardHistory()
	}
}

func (a *alarmApp) addZoneChange(zone string, now time.Time, state string) bool {
	changes := a.history[zone]
	if len(changes) > 0 && changes[len(changes)-1].State == state {
		return false
	}
	if len(changes) == zoneHistoryLimit {
		copy(changes, changes[1:])
		changes = changes[:len(changes)-1]
	}
	a.history[zone] = append(changes, zoneChange{At: now, State: state})
	return true
}

type dashboardStatus struct {
	AsOf               string                      `json:"as_of"`
	At                 time.Time                   `json:"at"`
	Live               bool                        `json:"live"`
	Armed              bool                        `json:"armed"`
	DayArmed           bool                        `json:"day_armed"`
	NightArmed         bool                        `json:"night_armed"`
	Parallel           bool                        `json:"parallel_overnight"`
	AlertPolicy        alarmMode                   `json:"alert_policy,omitempty"`
	Mode               alarmMode                   `json:"mode"`
	Period             string                      `json:"period"`
	Level              int                         `json:"level"`
	Phase              string                      `json:"phase"`
	ShabbatPaused      bool                        `json:"shabbat_paused"`
	LastError          string                      `json:"last_error,omitempty"`
	Decision           *alarmDecision              `json:"decision"`
	Trigger            []zoneMotion                `json:"trigger"`
	ActivePaths        []dashboardPath             `json:"active_paths,omitempty"`
	Zones              []dashboardZone             `json:"zones"`
	ModeHistory        [][4]any                    `json:"mode_history,omitempty"`
	DayHistory         [][4]any                    `json:"day_history,omitempty"`
	NightHistory       [][4]any                    `json:"night_history,omitempty"`
	PresenceHistory    [][4]any                    `json:"presence_history,omitempty"`
	Presence           *presenceChange             `json:"presence,omitempty"`
	MotionConfirmation dashboardMotionConfirmation `json:"motion_confirmation"`
	Policies           map[string]dashboardPolicy  `json:"policies,omitempty"`
	IssueHistory       []dashboardIssue            `json:"issue_history,omitempty"`
	Deadline           *dashboardDeadline          `json:"deadline,omitempty"`
	Step               *dashboardStep              `json:"step,omitempty"`
	Notifications      notificationSettings        `json:"notifications"`
	TelegramConfigured bool                        `json:"telegram_configured"`
}

type dashboardMotionConfirmation struct {
	Required int               `json:"required"`
	Day      policyMotionCount `json:"day"`
	Night    policyMotionCount `json:"night"`
}

type dashboardPolicy struct {
	Trigger     []zoneMotion    `json:"trigger"`
	Decision    *alarmDecision  `json:"decision"`
	ActivePaths []dashboardPath `json:"active_paths,omitempty"`
}

type dashboardZone struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Sensors []string `json:"sensors,omitempty"`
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

type dashboardPath struct {
	Steps        [][]string `json:"steps"`
	MatchedSteps int        `json:"matched_steps"`
}

func (a *alarmApp) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	switch request.Path {
	case "test-notification/telegram", "test-notification/pagefire", "test-notification/image":
		return a.testNotification(c, request)
	}
	if request.Path != "status" && request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, _ := c.Now()
	lane := &a.day
	if a.night.armed {
		lane = &a.night
	}
	if a.alertOwner != nil {
		lane = a.alertOwner
	}
	primary := a.dashboardPolicy(lane)
	status := dashboardStatus{
		AsOf: now.Format(time.TimeOnly), At: now, Live: true, Armed: a.isArmed(), Mode: a.mode(),
		DayArmed: a.day.armed, NightArmed: a.night.armed, Parallel: a.cfg.Policy.OvernightEntry != nil,
		Period: "Day", Trigger: primary.Trigger, Decision: primary.Decision, ActivePaths: primary.ActivePaths,
		ShabbatPaused: !a.automaticAllowed(c), LastError: a.lastError, Phase: "idle",
		Notifications: a.notifySettings(), TelegramConfigured: a.cfg.Policy.TelegramNotifyEntity != "",
		MotionConfirmation: dashboardMotionConfirmation{
			Required: a.cfg.UnexpectedMotionMinSensors, Day: a.day.motionCount(now), Night: a.night.motionCount(now),
		},
	}
	if a.alertOwner != nil {
		status.AlertPolicy = a.alertOwner.mode
	}
	if status.Parallel {
		status.Policies = map[string]dashboardPolicy{"day": a.dashboardPolicy(&a.day), "night": a.dashboardPolicy(&a.night)}
	}
	if n := len(a.presenceHistory); n > 0 {
		status.Presence = &a.presenceHistory[n-1]
	}
	if a.inNight(now) {
		status.Period = "Night"
	}
	if lane.decision != nil {
		status.Level = lane.decision.Level
		status.Step = &dashboardStep{ID: fmt.Sprintf("s%d", len(lane.path)), Label: lane.decision.Reason}
	}
	if status.ShabbatPaused {
		status.Phase = "paused"
	}
	if !a.stateLoaded || (!a.isArmed() && !a.masked && !a.readyToArm(c)) {
		status.Phase = "waiting_for_inputs"
	}
	if a.alert != alertIdle {
		status.Phase = string(a.alert)
	}
	if a.masked {
		status.Phase = "masked"
	}
	if info, err := a.alertTimer.Info(c); err == nil {
		labels := map[alertPhase]string{alertDelay: "Bell starts at", alertBell: "Bell ends at", alertIncident: "Siren ends at"}
		status.Deadline = deadline(now, info.Deadline, labels[a.alert])
	} else if !a.evaluateAt.IsZero() {
		label := "Arming qualification at"
		if a.masked {
			label = "Mask expires at"
		} else if a.isArmed() {
			label = "Path resets at"
		}
		status.Deadline = deadline(now, a.evaluateAt, label)
	}
	if request.Path == "dashboard-status" {
		start := now.Add(-zoneHistoryWindow)
		events := alarmHistoryWindow(a.historyEvents, start)
		for _, event := range events {
			if event.Mode != "" {
				change := [4]any{
					event.At.In(now.Location()).Format(time.TimeOnly), event.Mode, int64(now.Sub(event.At).Seconds()), event.Reason,
				}
				switch event.Policy {
				case armedDay:
					status.DayHistory = append(status.DayHistory, change)
				case armedNight:
					status.NightHistory = append(status.NightHistory, change)
				default:
					status.ModeHistory = append(status.ModeHistory, change)
				}
			}
		}
		for _, change := range presenceWindow(a.presenceHistory, now.Add(-presenceHistoryWindow)) {
			names := make([]string, 0, len(change.People))
			for _, person := range change.People {
				names = append(names, person.Name)
			}
			detail := strings.Join(names, ", ")
			if change.State == "home" && detail == "" {
				detail = "Person unconfirmed"
			}
			status.PresenceHistory = append(status.PresenceHistory, [4]any{
				change.At.In(now.Location()).Format(time.TimeOnly), change.State, int64(now.Sub(change.At).Seconds()), detail,
			})
		}
		status.IssueHistory = a.recentEvents(c, now)
		for _, id := range a.cfg.zoneIDs {
			config := a.cfg.Zones[id]
			zone := dashboardZone{ID: id, Name: config.Name}
			for _, entity := range config.PIRs {
				zone.Sensors = append(zone.Sensors, a.sensorName(c, id, entity))
			}
			for _, change := range zoneWindow(a.history[id], start) {
				zone.Changes = append(zone.Changes, [3]any{
					change.At.In(now.Location()).Format(time.TimeOnly), change.State, int64(now.Sub(change.At).Seconds()),
				})
			}
			status.Zones = append(status.Zones, zone)
		}
	}
	return appdgo.JSONResponse(http.StatusOK, status)
}

func (a *alarmApp) dashboardPolicy(lane *policyState) dashboardPolicy {
	view := dashboardPolicy{Trigger: append([]zoneMotion{}, lane.path...), Decision: lane.decision}
	if len(lane.pathPositions) == 0 {
		return view
	}
	for index, path := range a.modePolicy(lane).Paths {
		for next := 1; next < len(path); next++ {
			if _, active := lane.pathPositions[pathPosition{path: index, step: next}]; !active {
				continue
			}
			entry := dashboardPath{MatchedSteps: next, Steps: make([][]string, len(path))}
			for i, step := range path {
				entry.Steps[i] = step.Zones
			}
			view.ActivePaths = append(view.ActivePaths, entry)
		}
	}
	return view
}

func deadline(now, at time.Time, label string) *dashboardDeadline {
	remaining := max(int64(0), int64((at.Sub(now)+time.Second-1)/time.Second))
	return &dashboardDeadline{Label: label, Time: at.In(now.Location()).Format(time.TimeOnly), RemainingSeconds: remaining}
}
