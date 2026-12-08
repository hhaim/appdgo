package alarm

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/internal/model"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type configuration struct {
	Zones         map[string]zoneConfig  `json:"zones"`
	Timers        map[string]int         `json:"timers"`
	Levels        map[string]alertConfig `json:"levels"`
	Policy        policyConfig           `json:"policy"`
	Notifications *notificationSettings  `json:"notifications"`

	entities              []string
	zoneIDs               []string
	zoneByPIR             map[string]string
	nightStart, nightStop time.Duration
	delay, bell, siren    time.Duration
}

type zoneConfig struct {
	Name        string            `json:"name"`
	Location    string            `json:"location"`
	PIRs        []string          `json:"pirs"`
	SensorNames map[string]string `json:"sensor_names,omitempty"`
}

type policyConfig struct {
	SabathAware           bool         `json:"Sabath_aware"`
	PageFireOnStateChange bool         `json:"pagefire_on_state_change"`
	Household             string       `json:"household"`
	People                []string     `json:"people"`
	Shabbat               string       `json:"shabbat"`
	StateEntity           string       `json:"state_entity"`
	TelegramNotifyEntity  string       `json:"telegram_notify_entity"`
	Masks                 []maskConfig `json:"masks"`
	Outputs               struct {
		Bell  string `json:"bell"`
		Siren string `json:"siren"`
	} `json:"outputs"`
	Day   modeConfig `json:"Armed_day"`
	Night modeConfig `json:"Armed_night"`
}

type maskConfig struct {
	Entity string `json:"entity"`
	Timer  string `json:"duration_timer"`
}

type modeConfig struct {
	Start            string       `json:"start_time"`
	Stop             string       `json:"stop_time"`
	PathQuietSeconds int          `json:"path_quiet_seconds"`
	Trees            []disarmTree `json:"disarm_trees"`
	Paths            [][]pathStep `json:"paths"`
	Default          string       `json:"default_level"`
}

type pathStep struct {
	Zones []string `json:"zones"`
	Level string   `json:"level"`
}

type alertConfig struct {
	PageFire *notificationConfig `json:"pagefire"`
	Delay    string              `json:"delay_timer"`
	Bell     string              `json:"bell_timer"`
	Expiry   *struct {
		PageFire notificationConfig `json:"pagefire"`
		Siren    string             `json:"siren_timer"`
	} `json:"on_bell_expiry"`
}

type notificationConfig struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
}

const (
	householdArrived  = "household_arrived"
	nightWindowClosed = "night_window_closed"
	nightWindowOpen   = "night_window_open"
)

type disarmTree struct {
	Reason string `json:"reason"`
	When   rule   `json:"when"`
}

type rule struct {
	Event string `json:"event"`
	State string `json:"state"`
	All   []rule `json:"all"`
	Any   []rule `json:"any"`
}

func (r rule) validate(depth int) (requiresEvent bool, err error) {
	kinds := 0
	for _, present := range []bool{r.Event != "", r.State != "", r.All != nil, r.Any != nil} {
		if present {
			kinds++
		}
	}
	if depth > 16 || kinds != 1 {
		return false, fmt.Errorf("each rule must have one of event, state, all or any (maximum depth 16)")
	}
	switch {
	case r.Event != "":
		if r.Event != householdArrived && r.Event != nightWindowClosed {
			return false, fmt.Errorf("unknown disarm event %q", r.Event)
		}
		return true, nil
	case r.State != "":
		if r.State != nightWindowOpen {
			return false, fmt.Errorf("unknown disarm state %q", r.State)
		}
		return false, nil
	}
	children := r.All
	if r.Any != nil {
		children = r.Any
		requiresEvent = true
	}
	if len(children) == 0 {
		return false, fmt.Errorf("rule groups must be nonempty")
	}
	for _, child := range children {
		hasEvent, err := child.validate(depth + 1)
		if err != nil {
			return false, err
		}
		if r.Any != nil {
			requiresEvent = requiresEvent && hasEvent
		} else {
			requiresEvent = requiresEvent || hasEvent
		}
	}
	return requiresEvent, nil
}

func (r rule) matches(event string, night bool) bool {
	switch {
	case r.Event != "":
		return r.Event == event
	case r.State != "":
		return night
	case r.All != nil:
		for _, child := range r.All {
			if !child.matches(event, night) {
				return false
			}
		}
		return true
	default:
		for _, child := range r.Any {
			if child.matches(event, night) {
				return true
			}
		}
		return false
	}
}

func decodeConfig(raw json.RawMessage) (configuration, error) {
	cfg := configuration{Policy: policyConfig{
		PageFireOnStateChange: true, Shabbat: appdgo.HebcalEntity,
		Day: modeConfig{PathQuietSeconds: 1800}, Night: modeConfig{PathQuietSeconds: 1800},
	}}
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return cfg, err
	}
	p := &cfg.Policy
	if p.Shabbat != appdgo.HebcalEntity {
		return cfg, fmt.Errorf("policy.shabbat must be %s", appdgo.HebcalEntity)
	}
	if p.Day.Start != "" || p.Day.Stop != "" {
		return cfg, fmt.Errorf("set the schedule only under policy.Armed_night")
	}
	start, err := ada.ParseClock(p.Night.Start)
	if err != nil {
		return cfg, fmt.Errorf("policy.Armed_night.start_time: %w", err)
	}
	stop, err := ada.ParseClock(p.Night.Stop)
	if err != nil || start == stop {
		return cfg, fmt.Errorf("policy.Armed_night.stop_time must be a valid clock different from start_time")
	}
	cfg.nightStart, cfg.nightStop = start, stop
	if err := cfg.validateEntities(); err != nil {
		return cfg, err
	}
	if err := cfg.validateAlerts(); err != nil {
		return cfg, err
	}
	for _, entry := range []struct {
		name            string
		mode            *modeConfig
		trigger, reason string
	}{
		{"Armed_day", &p.Day, householdArrived, "Household arrived"},
		{"Armed_night", &p.Night, nightWindowClosed, "Night window closed"},
	} {
		if entry.mode.Trees == nil {
			entry.mode.Trees = []disarmTree{{Reason: entry.reason, When: rule{Event: entry.trigger}}}
		}
		if err := cfg.validateMode(*entry.mode); err != nil {
			return cfg, fmt.Errorf("policy.%s: %w", entry.name, err)
		}
	}
	return cfg, nil
}

func (cfg *configuration) validateEntities() error {
	seen := make(map[string]bool)
	add := func(entity string, domains ...string) error {
		domain, _, _ := strings.Cut(entity, ".")
		if !model.ValidEntity(entity) || !slices.Contains(domains, domain) {
			return fmt.Errorf("invalid entity %q, expected %s", entity, strings.Join(domains, " or "))
		}
		if seen[entity] {
			return fmt.Errorf("entity %q is listed more than once", entity)
		}
		seen[entity] = true
		cfg.entities = append(cfg.entities, entity)
		return nil
	}

	p := cfg.Policy
	if err := add(p.Household, "device_tracker", "person", "group", "sensor"); err != nil {
		return fmt.Errorf("policy.household: %w", err)
	}
	for _, person := range p.People {
		if err := add(person, "device_tracker", "person"); err != nil {
			return fmt.Errorf("policy.people: %w", err)
		}
	}
	if p.StateEntity != "" {
		if err := add(p.StateEntity, "input_text"); err != nil {
			return fmt.Errorf("policy.state_entity: %w", err)
		}
	}
	if p.TelegramNotifyEntity != "" && (!model.ValidEntity(p.TelegramNotifyEntity) || !strings.HasPrefix(p.TelegramNotifyEntity, "notify.")) {
		return fmt.Errorf("policy.telegram_notify_entity must be a Home Assistant notify entity")
	}
	if cfg.Notifications != nil && cfg.Notifications.Telegram && p.TelegramNotifyEntity == "" {
		return fmt.Errorf("policy.telegram_notify_entity is required to enable Telegram")
	}
	for _, output := range []string{p.Outputs.Bell, p.Outputs.Siren} {
		if err := add(output, "switch", "light", "siren", "input_boolean"); err != nil {
			return fmt.Errorf("policy.outputs: %w", err)
		}
	}
	if p.SabathAware {
		if err := add(p.Shabbat, "hebcal"); err != nil {
			return err
		}
	}
	for _, mask := range p.Masks {
		if err := add(mask.Entity, "input_button", "input_boolean", "binary_sensor", "switch"); err != nil {
			return fmt.Errorf("policy.masks: %w", err)
		}
		if cfg.duration(mask.Timer) == 0 {
			return fmt.Errorf("policy.masks: missing positive duration %q", mask.Timer)
		}
	}
	cfg.zoneByPIR = make(map[string]string)
	for id := range cfg.Zones {
		cfg.zoneIDs = append(cfg.zoneIDs, id)
	}
	slices.Sort(cfg.zoneIDs)
	if len(cfg.zoneIDs) == 0 {
		return fmt.Errorf("at least one PIR zone is required")
	}
	for _, id := range cfg.zoneIDs {
		zone := cfg.Zones[id]
		if strings.TrimSpace(id) == "" || strings.TrimSpace(zone.Name) == "" || (zone.Location != "in" && zone.Location != "out") || len(zone.PIRs) == 0 {
			return fmt.Errorf("zone %q needs a name, location in/out, and one or more PIRs", id)
		}
		for _, pir := range zone.PIRs {
			if err := add(pir, "binary_sensor"); err != nil {
				return fmt.Errorf("zone %s: %w", id, err)
			}
			cfg.zoneByPIR[pir] = id
		}
		for entity, name := range zone.SensorNames {
			if cfg.zoneByPIR[entity] != id || strings.TrimSpace(name) == "" || len(name) > 100 {
				return fmt.Errorf("zone %s sensor_names: %q must be a PIR in this zone with a name of 1–100 bytes", id, entity)
			}
		}
	}
	return nil
}

func (cfg configuration) duration(name string) time.Duration {
	seconds := cfg.Timers[name]
	if seconds <= 0 || seconds > 7*24*60*60 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (cfg *configuration) validateAlerts() error {
	if cfg.duration("away_seconds") == 0 || cfg.duration("all_clear_seconds") == 0 {
		return fmt.Errorf("away_seconds and all_clear_seconds must be positive (up to seven days)")
	}
	l0, l1, l2, l3 := cfg.Levels["L0"], cfg.Levels["L1"], cfg.Levels["L2"], cfg.Levels["L3"]
	_, hasL0 := cfg.Levels["L0"]
	if len(cfg.Levels) != 4 || !hasL0 || l0.PageFire != nil || l0.Expiry != nil || l0.Bell != "" || l0.Delay != "" ||
		!infoLevel(l1, "low") || !infoLevel(l2, "mid") ||
		l3.PageFire != nil || l3.Expiry == nil || l3.Expiry.PageFire != (notificationConfig{"incident", "high"}) {
		return fmt.Errorf("levels must define L0 quiet, L1 low info, L2 mid info, and L3 high incident")
	}
	cfg.delay, cfg.bell, cfg.siren = cfg.duration(l3.Delay), cfg.duration(l3.Bell), cfg.duration(l3.Expiry.Siren)
	if cfg.delay == 0 || cfg.bell == 0 || cfg.siren == 0 || cfg.siren > time.Minute {
		return fmt.Errorf("L3 requires positive delay and bell timers and a siren limit no longer than 60 seconds")
	}
	return nil
}

func infoLevel(level alertConfig, severity string) bool {
	return level.PageFire != nil && *level.PageFire == (notificationConfig{"info", severity}) &&
		level.Delay == "" && level.Bell == "" && level.Expiry == nil
}

func (cfg configuration) validateMode(mode modeConfig) error {
	if mode.PathQuietSeconds <= 0 || mode.PathQuietSeconds > 7*24*60*60 {
		return fmt.Errorf("path_quiet_seconds must be positive (up to seven days)")
	}
	if _, ok := cfg.Levels[mode.Default]; !ok {
		return fmt.Errorf("default_level must name a configured alert level")
	}
	if len(mode.Trees) == 0 {
		return fmt.Errorf("at least one disarm tree is required")
	}
	for _, tree := range mode.Trees {
		hasEvent, err := tree.When.validate(0)
		if err != nil {
			return err
		}
		if !hasEvent || strings.TrimSpace(tree.Reason) == "" {
			return fmt.Errorf("disarm trees need a reason and an event in every matching branch")
		}
	}
	for _, path := range mode.Paths {
		if len(path) == 0 || len(path) > 64 {
			return fmt.Errorf("a path needs between 1 and 64 steps")
		}
		for _, step := range path {
			if _, ok := cfg.Levels[step.Level]; !ok || len(step.Zones) == 0 {
				return fmt.Errorf("a path step needs zones and a configured alert level")
			}
			for _, zone := range step.Zones {
				if _, found := cfg.Zones[zone]; !found {
					return fmt.Errorf("unknown path zone %q", zone)
				}
			}
		}
	}
	return nil
}
