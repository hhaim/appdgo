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
	issueDisplayLimit           = 20
)

type historyEvent struct {
	At     time.Time `json:"at"`
	Mode   alarmMode `json:"mode,omitempty"`
	Level  int       `json:"level,omitempty"`
	Zone   string    `json:"zone,omitempty"`
	Entity string    `json:"entity,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Person string    `json:"person,omitempty"`
}

type dashboardIssue struct {
	At     string    `json:"at"`
	Mode   alarmMode `json:"mode,omitempty"`
	Level  int       `json:"level,omitempty"`
	Zone   string    `json:"zone,omitempty"`
	Sensor string    `json:"sensor,omitempty"`
	Reason string    `json:"reason,omitempty"`
	Person string    `json:"person,omitempty"`
}

func (a *alarmApp) addHistoryEvent(event historyEvent) {
	if len(a.historyEvents) == alarmHistoryLimit {
		copy(a.historyEvents, a.historyEvents[1:])
		a.historyEvents = a.historyEvents[:alarmHistoryLimit-1]
	}
	a.historyEvents = append(a.historyEvents, event)
}

func (a *alarmApp) recordMode(at time.Time, mode alarmMode, reason, person string) {
	for i := len(a.historyEvents) - 1; i >= 0; i-- {
		previous := a.historyEvents[i].Mode
		if previous == mode {
			return
		}
		if previous != "" {
			break
		}
	}
	a.addHistoryEvent(historyEvent{At: at, Mode: mode, Reason: reason, Person: person})
}

func (a *alarmApp) attributeDisarm(at time.Time, person string) {
	if person == "" {
		return
	}
	for i := len(a.historyEvents) - 1; i >= 0; i-- {
		event := &a.historyEvents[i]
		if event.At.Before(at) {
			return
		}
		if event.At.Equal(at) && event.Mode == disarmed {
			event.Person = person
			return
		}
	}
}

func alarmHistoryWindow(events []historyEvent, start time.Time) []historyEvent {
	first := sort.Search(len(events), func(i int) bool { return !events[i].At.Before(start) })
	// Include the prior mode as the timeline's starting state.
	for i := first - 1; i >= 0; i-- {
		if events[i].Mode != "" {
			return append([]historyEvent{events[i]}, events[first:]...)
		}
	}
	return events[first:]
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

func (a *alarmApp) latestIssue(c *appdgo.AppContext, events []historyEvent, now time.Time) []dashboardIssue {
	last := len(events) - 1
	for last >= 0 && events[last].Level == 0 {
		last--
	}
	if last < 0 {
		return nil
	}
	first := last
	for first > 0 && events[first].Mode == "" {
		first--
	}
	if events[first].Mode == modeNoData {
		first++
	}
	if last+1 < len(events) && (events[last+1].Mode == disarmed || events[last+1].Mode == masked) {
		last++
	}
	rows := make([]dashboardIssue, 0, min(last-first+1, issueDisplayLimit))
	for i := last; i >= first; i-- {
		if len(rows) == issueDisplayLimit-1 && i > first {
			// Keep the start of the issue even when the middle is truncated.
			i = first
		}
		event := events[i]
		row := dashboardIssue{
			At: event.At.In(now.Location()).Format(time.RFC3339Nano), Mode: event.Mode, Level: event.Level,
			Zone: event.Zone, Reason: event.Reason, Person: event.Person,
		}
		if event.Entity != "" {
			row.Sensor = a.sensorName(c, event.Zone, event.Entity)
		}
		rows = append(rows, row)
	}
	return rows
}
