package alarm

import (
	"appdgo"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Accept attribution only when the individual edge and the household edge
// describe the same change. Aggregate trackers may update a few seconds later.
const presenceCorrelation = 5 * time.Second

type residentEdge struct {
	at              time.Time
	name, direction string
}

type arrivalNotice struct {
	at     time.Time
	mode   alarmMode
	reason string
}

func (a *alarmApp) residentChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	now, _ := c.Now()
	a.recordPresence(c, now)
	if !change.Old.Usable || !change.New.Usable {
		a.presenceEdge = residentEdge{}
		a.lastDeparture = ""
		a.flushArrivalNotice(c, "")
		return
	}
	old, next := change.Old.Value, change.New.Value
	if next == "home" {
		a.lastDeparture = ""
	}
	if old == "not_home" && next == "home" {
		a.confirmOvernightArrival(c, now, a.residentName(c, change.EntityID))
	}
	if (old != "home" || next != "not_home") && (old != "not_home" || next != "home") {
		a.presenceEdge = residentEdge{}
		return
	}
	for _, entity := range a.cfg.Policy.People {
		if entity != change.EntityID && value(c, entity) != "not_home" {
			return
		}
	}
	name := a.residentName(c, change.EntityID)
	if name == "" {
		a.presenceEdge = residentEdge{}
		return
	}
	a.presenceEdge = residentEdge{at: now, name: name, direction: next}
	if next == "home" && a.arrivalNotice != nil && value(c, a.cfg.Policy.Household) == "home" {
		if elapsed := now.Sub(a.arrivalNotice.at); elapsed >= 0 && elapsed <= presenceCorrelation {
			a.flushArrivalNotice(c, name)
		}
	}
	if next == "not_home" && !a.awayBegan.IsZero() &&
		now.Sub(a.awayBegan) <= presenceCorrelation && value(c, a.cfg.Policy.Household) == "not_home" {
		a.lastDeparture = name
	}
}

func (a *alarmApp) householdChanged(c *appdgo.AppContext, change appdgo.StateChange) {
	now, _ := c.Now()
	a.recordPresence(c, now)
	var person string
	if change.New.Usable && change.New.Value == a.presenceEdge.direction &&
		!a.presenceEdge.at.IsZero() && now.Sub(a.presenceEdge.at) <= presenceCorrelation {
		person = a.presenceEdge.name
	}
	a.presenceEdge = residentEdge{}
	if !change.New.Usable || change.New.Value != "not_home" {
		a.awayBegan = time.Time{}
		a.lastDeparture = ""
	}
	if !change.New.Usable || change.New.Value != "home" {
		a.deferredArrival = nil
		a.flushArrivalNotice(c, "")
	}
	if change.Old.Usable && change.New.Usable {
		switch {
		case change.Old.Value == "home" && change.New.Value == "not_home":
			a.awayBegan = now
			a.lastDeparture = person
		case change.Old.Value == "not_home" && change.New.Value == "home":
			if a.isArmed() && !a.automaticAllowed(c) {
				a.deferredArrival = &person
			} else {
				a.disarmForEvent(c, householdArrived, person)
			}
		}
	}
	a.evaluate(c)
}

func (a *alarmApp) waitForArrivalNotice(c *appdgo.AppContext, now time.Time, mode alarmMode, reason string) bool {
	if len(a.cfg.Policy.People) == 0 {
		return false
	}
	for _, entity := range a.cfg.Policy.People {
		if value(c, entity) != "not_home" {
			return false
		}
	}
	if err := a.arrivalTimer.Start(c, presenceCorrelation, func(c *appdgo.AppContext) {
		a.flushArrivalNotice(c, "")
	}); err != nil {
		a.fail(c, "wait for alarm arrival notification attribution", err)
		return false
	}
	a.arrivalNotice = &arrivalNotice{at: now, mode: mode, reason: reason}
	return true
}

func (a *alarmApp) flushArrivalNotice(c *appdgo.AppContext, name string) {
	if pending := a.arrivalNotice; pending != nil {
		a.arrivalNotice = nil
		_, _ = a.arrivalTimer.Cancel(c)
		a.attributeDisarm(c, pending.mode, pending.at, name)
		a.modeNotice(c, pending.at, pending.mode, false, pending.reason, name)
	}
}

func (a *alarmApp) observeEntry(now time.Time, zone string) {
	entry := a.cfg.Policy.OvernightEntry
	if zone == entry.Path[a.entryStep] {
		a.entryStep++
		if a.entryStep == len(entry.Path) {
			a.entryStep = 0
			a.entryUntil = now.Add(time.Duration(entry.WindowSeconds) * time.Second)
		}
	} else if zone == entry.Path[0] {
		a.entryStep = 1
	} else {
		a.entryStep = 0
	}
}

func (a *alarmApp) confirmOvernightArrival(c *appdgo.AppContext, now time.Time, name string) {
	if a.cfg.Policy.OvernightEntry == nil || !a.inNight(now) || !a.day.armed ||
		a.entryUntil.IsZero() || now.After(a.entryUntil) || !a.automaticAllowed(c) {
		return
	}
	const reason = "Overnight entry path and resident arrival confirmed"
	a.disarm(c, &a.day, disarmed, "", reason, name)
	a.disarm(c, &a.night, disarmed, "", reason, name)
	a.evaluate(c)
}

type residentLabel struct {
	Name    string `json:"name"`
	Initial string `json:"initial"`
}

type presenceChange struct {
	At           time.Time       `json:"at"`
	State        string          `json:"state"`
	Household    string          `json:"household,omitempty"`
	People       []residentLabel `json:"people,omitempty"`
	PersonStates []string        `json:"person_states,omitempty"`
}

func (a *alarmApp) residentName(c *appdgo.AppContext, entity string) string {
	if name := a.cfg.Policy.PersonNames[entity]; name != "" {
		return strings.TrimSpace(name)
	}
	state, _ := c.GetState(entity)
	name, _ := state.Attributes["friendly_name"].(string)
	return strings.TrimSpace(name)
}

func presenceState(c *appdgo.AppContext, entity string) string {
	state := value(c, entity)
	if state == "home" || state == "not_home" {
		return state
	}
	return "unknown"
}

func (a *alarmApp) recordPresence(c *appdgo.AppContext, now time.Time) {
	change := presenceChange{At: now, State: "no data", Household: presenceState(c, a.cfg.Policy.Household)}
	if change.Household == "not_home" {
		change.State = "away"
	}
	if change.Household == "home" {
		change.State = "home"
	}
	for _, entity := range a.cfg.Policy.People {
		state := presenceState(c, entity)
		change.PersonStates = append(change.PersonStates, state)
		if state != "home" {
			continue
		}
		name := a.residentName(c, entity)
		if name == "" {
			_, name, _ = strings.Cut(entity, ".")
		}
		initial, _ := utf8.DecodeRuneInString(name)
		change.People = append(change.People, residentLabel{Name: name, Initial: string(unicode.ToUpper(initial))})
		change.State = "home"
	}
	if a.addPresenceChange(change) {
		_ = c.CheckpointDashboardHistory()
	}
}

func (a *alarmApp) addPresenceChange(change presenceChange) bool {
	if n := len(a.presenceHistory); n > 0 {
		last := a.presenceHistory[n-1]
		if last.State == change.State && last.Household == change.Household &&
			slices.Equal(last.People, change.People) && slices.Equal(last.PersonStates, change.PersonStates) {
			return false
		}
		if n == alarmHistoryLimit {
			copy(a.presenceHistory, a.presenceHistory[1:])
			a.presenceHistory = a.presenceHistory[:n-1]
		}
	}
	a.presenceHistory = append(a.presenceHistory, change)
	return true
}
