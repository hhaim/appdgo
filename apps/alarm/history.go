package alarm

import (
	"appdgo"
	"sort"
	"strings"
	"time"
)

const (
	modeNoData        alarmMode = "no data"
	alarmHistoryLimit           = 512
	eventDisplayLimit           = 20
)

type historyEvent struct {
	At     time.Time `json:"at"`
	Policy alarmMode `json:"policy,omitempty"`
	Mode   alarmMode `json:"mode,omitempty"`
	Level  int       `json:"level,omitempty"`
	Zone   string    `json:"zone,omitempty"`
	Entity string    `json:"entity,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Person string    `json:"person,omitempty"`
}

type dashboardIssue struct {
	At     string    `json:"at"`
	Policy alarmMode `json:"policy,omitempty"`
	Mode   alarmMode `json:"mode,omitempty"`
	Level  int       `json:"level,omitempty"`
	Zone   string    `json:"zone,omitempty"`
	Sensor string    `json:"sensor,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Person string    `json:"person,omitempty"`
}

func (a *alarmApp) addHistoryEvent(c *appdgo.AppContext, event historyEvent) {
	if len(a.historyEvents) == alarmHistoryLimit {
		copy(a.historyEvents, a.historyEvents[1:])
		a.historyEvents = a.historyEvents[:alarmHistoryLimit-1]
	}
	a.historyEvents = append(a.historyEvents, event)
	if c != nil {
		_ = c.CheckpointDashboardHistory()
	}
}

func (a *alarmApp) historyPolicy(mode alarmMode) alarmMode {
	if a.cfg.Policy.OvernightEntry == nil {
		return ""
	}
	return mode
}

func (a *alarmApp) recordSharedMode(c *appdgo.AppContext, at time.Time, mode alarmMode, reason string) {
	a.recordPolicyMode(c, at, armedDay, mode, reason, "")
	if a.cfg.Policy.OvernightEntry != nil {
		a.recordPolicyMode(c, at, armedNight, mode, reason, "")
	}
}

func (a *alarmApp) recordPolicyMode(c *appdgo.AppContext, at time.Time, policy, mode alarmMode, reason, person string) {
	policy = a.historyPolicy(policy)
	for i := len(a.historyEvents) - 1; i >= 0; i-- {
		event := a.historyEvents[i]
		if event.Policy != policy {
			continue
		}
		previous := event.Mode
		if previous == mode {
			return
		}
		if previous != "" {
			break
		}
	}
	a.addHistoryEvent(c, historyEvent{At: at, Policy: policy, Mode: mode, Reason: reason, Person: person})
}

func (a *alarmApp) attributeDisarm(c *appdgo.AppContext, policy alarmMode, at time.Time, person string) {
	if person == "" {
		return
	}
	for i := len(a.historyEvents) - 1; i >= 0; i-- {
		event := &a.historyEvents[i]
		if event.At.Before(at) {
			return
		}
		if event.At.Equal(at) && event.Mode == disarmed && event.Policy == a.historyPolicy(policy) {
			event.Person = person
			_ = c.CheckpointDashboardHistory()
			return
		}
	}
}

func alarmHistoryWindow(events []historyEvent, start time.Time) []historyEvent {
	first := sort.Search(len(events), func(i int) bool { return !events[i].At.Before(start) })
	// Retain the last known state at the left edge of each track.
	var seed []historyEvent
	seen := make(map[alarmMode]bool, 3)
	for i := first - 1; i >= 0; i-- {
		event := events[i]
		if event.Mode != "" && !seen[event.Policy] {
			seed = append(seed, event)
			seen[event.Policy] = true
		}
	}
	if len(seed) > 0 {
		for i, j := 0, len(seed)-1; i < j; i, j = i+1, j-1 {
			seed[i], seed[j] = seed[j], seed[i]
		}
		return append(seed, events[first:]...)
	}
	return events[first:]
}

func (a *alarmApp) historyForCheckpoint(start time.Time) []historyEvent {
	first, count := len(a.historyEvents), 0
	for first > 0 && count < eventDisplayLimit {
		first--
		if a.historyEvents[first].Mode != modeNoData {
			count++
		}
	}
	var events []historyEvent
	for _, event := range alarmHistoryWindow(a.historyEvents[:first], start) {
		if event.Mode != "" {
			event.Person = ""
			events = append(events, event)
		}
	}
	return append(events, a.historyEvents[first:]...)
}

func presenceWindow(changes []presenceChange, start time.Time) []presenceChange {
	first := sort.Search(len(changes), func(i int) bool { return changes[i].At.After(start) })
	if first == 0 {
		return changes
	}
	seed := changes[first-1]
	seed.At = start
	return append([]presenceChange{seed}, changes[first:]...)
}

func (a *alarmApp) sensorName(c *appdgo.AppContext, zone, entity string) string {
	if name := a.cfg.Zones[zone].SensorNames[entity]; name != "" {
		return strings.TrimSpace(name)
	}
	state, _ := c.GetState(entity)
	if name, _ := state.Attributes["friendly_name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return entity
}

func (a *alarmApp) recentEvents(c *appdgo.AppContext, now time.Time) []dashboardIssue {
	rows := make([]dashboardIssue, 0, min(len(a.historyEvents), eventDisplayLimit))
	for i := len(a.historyEvents) - 1; i >= 0 && len(rows) < eventDisplayLimit; i-- {
		event := a.historyEvents[i]
		if event.Mode == modeNoData {
			continue
		}
		row := dashboardIssue{
			At: event.At.In(now.Location()).Format(time.RFC3339Nano), Policy: event.Policy, Mode: event.Mode, Level: event.Level,
			Zone: event.Zone, Reason: event.Reason, Person: event.Person,
		}
		if event.Entity != "" {
			row.Sensor = a.sensorName(c, event.Zone, event.Entity)
		}
		rows = append(rows, row)
	}
	return rows
}
