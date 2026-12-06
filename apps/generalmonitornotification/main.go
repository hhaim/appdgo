package generalmonitornotification

import (
	"appdgo"
	"crypto/rand"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type phase string

const (
	clear         phase = "clear"
	waitingSample phase = "waiting_sample"
	qualifying    phase = "qualifying"
	open          phase = "open"
	unavailable   phase = "unavailable"
)

type monitor struct {
	evaluations []*evaluation
	byEntity    map[string][]*evaluation
	samplers    []*sampler
	retry       appdgo.OneShotTimer
	recent      []*episode
	days        map[string]int
}

type evaluation struct {
	rule        *rule
	entity      string
	routes      []*binding
	sampler     *sampler
	timer       appdgo.OneShotTimer
	since       time.Time
	active      *episode
	evaluated   bool
	unavailable string
}

func (e *evaluation) phase() phase {
	switch {
	case e.active != nil:
		return open
	case e.unavailable != "":
		return unavailable
	case !e.since.IsZero():
		return qualifying
	case !e.evaluated:
		return waitingSample
	default:
		return clear
	}
}

type sampler struct {
	interval    time.Duration
	next        time.Time
	timer       appdgo.OneShotTimer
	evaluations []*evaluation
}

type episode struct {
	ID             string               `json:"id"`
	Rule           string               `json:"rule,omitempty"`
	Entity         string               `json:"entity,omitempty"`
	Priority       string               `json:"priority,omitempty"`
	Summary        string               `json:"summary,omitempty"`
	Reading        string               `json:"reading,omitempty"`
	Since          time.Time            `json:"since,omitzero"`
	Started        time.Time            `json:"started,omitzero"`
	Recovered      time.Time            `json:"recovered,omitzero"`
	Recovery       string               `json:"recovery,omitempty"`
	ClearedValue   string               `json:"cleared_value,omitempty"`
	Deliveries     map[string]*delivery `json:"deliveries"`
	ObservationGap bool                 `json:"observation_gap,omitempty"`
	Reconcile      bool                 `json:"reconcile,omitempty"`
}

func (a *monitor) initialize(c *appdgo.AppContext) error {
	for _, counter := range []struct{ name, help string }{
		{"issues_detected_total", "Rule and sensor episodes opened."},
		{"issues_recovered_total", "Open episodes cleared by a valid observation."},
		{"rule_inputs_unavailable_total", "Rule and sensor pairs entering an unavailable state."},
		{"notifications_acknowledged_total", "Opening and recovery messages acknowledged per route."},
		{"notification_attempt_failures_total", "Notification attempts rejected or left without a confirmed receipt."},
	} {
		if err := c.AddCount(counter.name, counter.help); err != nil {
			return err
		}
	}
	for entity, evaluations := range a.byEntity {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: entity, Attribute: "all"}, func(c *appdgo.AppContext, event appdgo.StateChange) {
			now, _ := c.Now()
			for _, e := range evaluations {
				match, reason := e.rule.compare(event.New)
				if e.sampler == nil || reason != "" {
					a.observe(c, e, event.New, match, reason, now)
				}
			}
		}); err != nil {
			return err
		}
	}
	now, _ := c.Now()
	for _, s := range a.samplers {
		s.next = now.Add(s.interval)
		if err := s.timer.Start(c, s.interval, func(c *appdgo.AppContext) { a.sample(c, s) }); err != nil {
			return err
		}
	}
	c.Log("general monitor initialized rule_sensor_pairs=%d unique_sensors=%d sampling_intervals=%d", len(a.evaluations), len(a.byEntity), len(a.samplers))
	for _, e := range a.evaluations {
		state, _ := c.GetState(e.entity)
		match, reason := e.rule.compare(state)
		if e.sampler == nil || reason != "" {
			a.observe(c, e, state, match, reason, now)
		}
		a.pumpRoutes(c, e)
	}
	return nil
}

func (a *monitor) sample(c *appdgo.AppContext, s *sampler) {
	now, _ := c.Now()
	if !now.Before(s.next) {
		late := now.Sub(s.next)
		s.next = s.next.Add((late/s.interval + 1) * s.interval)
		for _, e := range s.evaluations {
			if late >= s.interval {
				a.cancelQualification(c, e, "missed scheduled sample")
			}
			state, _ := c.GetState(e.entity)
			match, reason := e.rule.compare(state)
			a.observe(c, e, state, match, reason, now)
		}
	}
	if err := s.timer.Start(c, s.next.Sub(now), func(c *appdgo.AppContext) { a.sample(c, s) }); err != nil {
		c.LogError("general monitor cannot schedule sampling", err)
	}
}

func (a *monitor) observe(c *appdgo.AppContext, e *evaluation, state appdgo.StateSnapshot, match bool, reason string, now time.Time) {
	e.evaluated = true
	if reason != "" {
		if e.unavailable == "" {
			_ = c.Inc("rule_inputs_unavailable_total", 1)
			c.Log("general monitor rule=%s sensor=%s unavailable reason=%s", e.rule.ID, e.entity, reason)
		}
		e.unavailable = reason
		if e.active != nil {
			e.active.ObservationGap = true
		}
		a.cancelQualification(c, e, reason)
		return
	}
	if e.unavailable != "" {
		c.Log("general monitor rule=%s sensor=%s usable again value=%q", e.rule.ID, e.entity, limitText(state.Value, 80))
		e.unavailable = ""
	}
	if !match {
		a.cancelQualification(c, e, "reading no longer matches")
		if e.active != nil {
			a.recover(c, e, state, now)
		}
		a.reconcile(c, e, now)
		a.pumpRoutes(c, e)
		return
	}
	if e.active != nil {
		a.pumpRoutes(c, e)
		return
	}
	if e.since.IsZero() {
		e.since = now
		if e.rule.hold > 0 {
			c.Log("general monitor qualifying rule=%s sensor=%s value=%q deadline=%s", e.rule.ID, e.entity, limitText(state.Value, 80), now.Add(e.rule.hold).Format(time.RFC3339))
		}
	}
	remaining := e.since.Add(e.rule.hold).Sub(now)
	if remaining <= 0 {
		a.openEpisode(c, e, state, now)
		return
	}
	if e.sampler == nil && !e.timer.Active() {
		if err := e.timer.Start(c, remaining, func(c *appdgo.AppContext) {
			state, _ := c.GetState(e.entity)
			match, reason := e.rule.compare(state)
			now, _ := c.Now()
			a.observe(c, e, state, match, reason, now)
		}); err != nil {
			c.LogError("general monitor cannot schedule hold for "+e.entity, err)
			e.since = time.Time{}
		}
	}
}

func (a *monitor) cancelQualification(c *appdgo.AppContext, e *evaluation, reason string) {
	if !e.since.IsZero() {
		c.Log("general monitor cancelled hold rule=%s sensor=%s reason=%s", e.rule.ID, e.entity, reason)
		e.since = time.Time{}
	}
	if _, err := e.timer.Cancel(c); err != nil {
		c.LogError("general monitor cannot cancel hold for "+e.entity, err)
	}
}

func (a *monitor) openEpisode(c *appdgo.AppContext, e *evaluation, state appdgo.StateSnapshot, now time.Time) {
	row := &episode{
		ID: rand.Text(), Rule: e.rule.ID, Entity: e.entity, Priority: e.rule.Priority,
		Summary: e.message(e.rule.Message, state), Reading: e.reading(state), Since: e.since, Started: now,
		Deliveries: make(map[string]*delivery, len(e.routes)),
	}
	if _, err := e.timer.Cancel(c); err != nil {
		c.LogError("general monitor cannot cancel elapsed hold for "+e.entity, err)
	}
	e.since = time.Time{}
	for _, b := range e.routes {
		row.Deliveries[b.route.ID] = &delivery{Opening: notification{Status: queued}}
	}
	e.active = row
	a.days[localDate(now)]++
	a.recent = append([]*episode{row}, a.recent...)
	a.prune(now)
	_ = c.Inc("issues_detected_total", 1)
	c.Log("general monitor opened rule=%s sensor=%s value=%q episode=%s", e.rule.ID, e.entity, row.Reading, row.ID)
	a.pumpRoutes(c, e)
}

func (a *monitor) recover(c *appdgo.AppContext, e *evaluation, state appdgo.StateSnapshot, now time.Time) {
	row := e.active
	e.active = nil
	row.Recovered = now
	row.Recovery = e.message(e.rule.Recovery, state)
	row.ClearedValue = e.reading(state)
	_ = c.Inc("issues_recovered_total", 1)
	c.Log("general monitor recovered rule=%s sensor=%s value=%q episode=%s", e.rule.ID, e.entity, row.ClearedValue, row.ID)
	for _, b := range e.routes {
		d := row.Deliveries[b.route.ID]
		b.last = d
		if b.pending != nil || d.Opening.Status != sending && !d.Opening.Possible {
			if d.Opening.pending() {
				d.Opening.Status = skipped
			}
			continue
		}
		if d.Opening.Status == sending || b.wantsRecovery(e.rule) {
			b.pending = row
		}
	}
}

func (r *rule) compare(state appdgo.StateSnapshot) (bool, string) {
	if !state.Usable {
		if state.Value == "" {
			return false, "missing reading"
		}
		return false, "unusable reading"
	}
	unit, _ := state.Attributes["unit_of_measurement"].(string)
	if r.Unit != "" && unit != r.Unit {
		return false, "unexpected unit"
	}
	if r.thresholdNumber == nil {
		return state.Value == r.thresholdText, ""
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(state.Value), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return false, "expected a finite number"
	}
	threshold := *r.thresholdNumber
	switch r.Operator {
	case "gt":
		return value > threshold, ""
	case "lt":
		return value < threshold, ""
	default:
		return value == threshold, ""
	}
}

func (e *evaluation) reading(state appdgo.StateSnapshot) string {
	unit, _ := state.Attributes["unit_of_measurement"].(string)
	return strings.TrimSpace(limitText(state.Value, 80) + " " + limitText(unit, 24))
}

var placeholders = regexp.MustCompile(`\{[^{}]*\}|[{}]`)
var templateFields = map[string]bool{
	"{sensor}": true, "{entity}": true, "{value}": true, "{threshold}": true,
	"{unit}": true, "{duration}": true, "{rule}": true,
}

func validateTemplate(text string) error {
	if strings.TrimSpace(text) == "" || len(text) > 240 || strings.ContainsAny(text, "\r\n") {
		return fmt.Errorf("message templates must be one line with 1–240 bytes")
	}
	for _, token := range placeholders.FindAllString(text, -1) {
		if !templateFields[token] {
			return fmt.Errorf("unknown message placeholder %q", token)
		}
	}
	return nil
}

func (e *evaluation) message(template string, state appdgo.StateSnapshot) string {
	name, _ := state.Attributes["friendly_name"].(string)
	if strings.TrimSpace(name) == "" {
		name = e.entity
	}
	unit, _ := state.Attributes["unit_of_measurement"].(string)
	message := strings.NewReplacer(
		"{sensor}", name, "{entity}", e.entity, "{value}", state.Value,
		"{threshold}", e.rule.thresholdText, "{unit}", unit, "{duration}", e.rule.hold.String(), "{rule}", e.rule.Label,
	).Replace(template)
	message = strings.Join(strings.Fields(message), " ")
	if message == "" {
		message = name
	}
	return limitText(message, 400)
}

func limitText(value string, size int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	if len(value) <= size {
		return value
	}
	for !utf8.RuneStart(value[size]) {
		size--
	}
	return value[:size]
}

func localDate(now time.Time) string { return now.Format(time.DateOnly) }

func (a *monitor) prune(now time.Time) {
	first := localDate(now.AddDate(0, 0, -6))
	for day := range a.days {
		if day < first {
			delete(a.days, day)
		}
	}
	for len(a.recent) > 0 && (len(a.recent) > 5 || localDate(a.recent[len(a.recent)-1].Started.In(now.Location())) < first) {
		a.recent = a.recent[:len(a.recent)-1]
	}
}
