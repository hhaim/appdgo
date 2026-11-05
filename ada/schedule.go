// Package ada contains reusable Go equivalents of the local ada Python helpers.
// Scheduling model/parsing is pure; runtime ownership and dispatch live in appdgo.
package ada

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
)

type Point struct {
	Time string `json:"t"`
	Day  int    `json:"d"`
}
type Rule struct {
	Start Point  `json:"start"`
	End   Point  `json:"end"`
	Mode  string `json:"mode,omitempty"`
}
type ScheduleConfig struct {
	Rules          []Rule `json:"rules"`
	DisableStartup bool   `json:"disable_startup,omitempty"`
	EventType      string `json:"event_type,omitempty"`
}

func decode(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("one JSON value is required")
	}
	return nil
}

// UnmarshalJSON accepts the original ada.schedule array, including global_cfg,
// or the explicit {rules,disable_startup,event_type} object used by Go apps.
func (c *ScheduleConfig) UnmarshalJSON(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return errors.New("schedule is empty")
	}
	var result ScheduleConfig
	if raw[0] == '[' {
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(row, &keys); err != nil {
				return err
			}
			if _, ok := keys["global_cfg"]; ok {
				var settings struct {
					Global  bool `json:"global_cfg"`
					Disable bool `json:"disable_startup"`
				}
				if err := decode(row, &settings); err != nil {
					return err
				}
				result.DisableStartup = settings.Disable
			} else {
				var rule Rule
				if err := decode(row, &rule); err != nil {
					return err
				}
				result.Rules = append(result.Rules, rule)
			}
		}
	} else {
		type plain ScheduleConfig
		var object plain
		if err := decode(raw, &object); err != nil {
			return err
		}
		result = ScheduleConfig(object)
	}
	validated, err := result.Validated()
	if err != nil {
		return err
	}
	*c = validated
	return nil
}

func (c ScheduleConfig) Validated() (ScheduleConfig, error) {
	if len(c.Rules) == 0 || len(c.Rules) > 64 {
		return ScheduleConfig{}, errors.New("schedule needs 1–64 rules")
	}
	c.Rules = append([]Rule(nil), c.Rules...)
	if c.EventType == "" {
		c.EventType = "hebcal.event"
	}
	if len(c.EventType) > 255 {
		return ScheduleConfig{}, errors.New("schedule event type is too long")
	}
	for i := range c.Rules {
		r := &c.Rules[i]
		s, err := ParseClock(r.Start.Time)
		if err != nil {
			return ScheduleConfig{}, fmt.Errorf("rule %d start: %w", i, err)
		}
		e, err := ParseClock(r.End.Time)
		if err != nil {
			return ScheduleConfig{}, fmt.Errorf("rule %d end: %w", i, err)
		}
		if r.Start.Day < 0 || r.Start.Day > 7 || r.End.Day < 0 || r.End.Day > 7 || (r.Start.Day == 0) != (r.End.Day == 0) {
			return ScheduleConfig{}, fmt.Errorf("rule %d: use weekdays 1–7 (Sunday–Saturday), or zero for both event-template days", i)
		}
		if r.Start.Day == r.End.Day && s == e {
			return ScheduleConfig{}, fmt.Errorf("rule %d has a zero-length window", i)
		}
		if r.Mode == "" {
			r.Mode = "default"
		}
		if len(r.Mode) > 128 {
			return ScheduleConfig{}, errors.New("schedule mode is too long")
		}
	}
	return c, nil
}

var clockPattern = regexp.MustCompile(`^\s*(\d{1,2})\s*:\s*(\d{2})(?:\s*:\s*(\d{2}))?\s*$`)

func ParseClock(value string) (time.Duration, error) {
	parts := clockPattern.FindStringSubmatch(value)
	if parts == nil {
		return 0, errors.New("time must be HH:MM or HH:MM:SS")
	}
	h, _ := strconv.Atoi(parts[1])
	m, _ := strconv.Atoi(parts[2])
	s := 0
	if parts[3] != "" {
		s, _ = strconv.Atoi(parts[3])
	}
	if h > 23 || m > 59 || s > 59 {
		return 0, errors.New("time of day is out of range")
	}
	return time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second, nil
}

func DayOfWeek(day int) (time.Weekday, error) {
	if day < 1 || day > 7 {
		return 0, errors.New("weekday must be 1–7, Sunday–Saturday")
	}
	return time.Weekday(day - 1), nil
}

// CivilDate is a UTC carrier of a calendar date, not a conversion of its clock.
func CivilDate(value time.Time) time.Time {
	y, m, d := value.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ClockOnDate skips nonexistent DST times and selects the first occurrence of
// an ambiguous clock. It also handles zones with non-hour DST shifts.
func ClockOnDate(date time.Time, clock time.Duration, location *time.Location) (time.Time, bool) {
	if clock < 0 || clock >= 24*time.Hour || location == nil {
		return time.Time{}, false
	}
	civil := CivilDate(date).Add(clock)
	y, m, d := civil.Date()
	h, min, sec := civil.Clock()
	approx := time.Date(y, m, d, h, min, sec, 0, location)
	var earliest time.Time
	for _, delta := range []time.Duration{-36 * time.Hour, 0, 36 * time.Hour} {
		_, offset := approx.Add(delta).Zone()
		candidate := civil.Add(-time.Duration(offset) * time.Second).In(location)
		cy, cm, cd := candidate.Date()
		ch, cmin, cs := candidate.Clock()
		if cy == y && cm == m && cd == d && ch == h && cmin == min && cs == sec && (earliest.IsZero() || candidate.Before(earliest)) {
			earliest = candidate
		}
	}
	return earliest, !earliest.IsZero()
}

// WeeklyWindow finds the current/preceding occurrence of a weekly rule. If an
// endpoint is nonexistent due to DST, the whole occurrence is skipped.
func (r Rule) WeeklyWindow(now time.Time) (time.Time, time.Time, bool) {
	if r.Start.Day < 1 || r.Start.Day > 7 || r.End.Day < 1 || r.End.Day > 7 {
		return time.Time{}, time.Time{}, false
	}
	s, err := ParseClock(r.Start.Time)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	e, err := ParseClock(r.End.Time)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	date := CivilDate(now)
	startDay := time.Weekday(r.Start.Day - 1)
	back := (int(date.Weekday()) - int(startDay) + 7) % 7
	startDate := date.AddDate(0, 0, -back)
	days := (r.End.Day - r.Start.Day + 7) % 7
	if days == 0 && e < s {
		days = 7
	}
	for i := 0; i < 2; i++ {
		date := startDate.AddDate(0, 0, -7*i)
		start, valid := ClockOnDate(date, s, now.Location())
		if !valid || now.Before(start) {
			continue
		}
		end, valid := ClockOnDate(date.AddDate(0, 0, days), e, now.Location())
		if valid && end.After(start) {
			return start, end, true
		}
	}
	return time.Time{}, time.Time{}, false
}

func (r Rule) Matches(now time.Time) bool {
	start, end, ok := r.WeeklyWindow(now)
	return ok && !now.Before(start) && now.Before(end)
}
func (c ScheduleConfig) Match(now time.Time) (int, bool) {
	for i, rule := range c.Rules {
		if rule.Matches(now) {
			return i, true
		}
	}
	return -1, false
}
