package cwbirrigation

import (
	"appdgo"
	"appdgo/ada"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

const (
	defaultEVRateSensor = "sensor.wb_irrigation_fao56"
	defaultRainSensor   = "sensor.wb_irrigation_rain_day"
)

type config struct {
	Enabled       string             `json:"enabled"`
	WaterMeter    string             `json:"water_meter"`
	EVRateSensor  string             `json:"ev_rate_sensor"`
	RainSensor    string             `json:"rain_total_sensor"`
	Temperature   float64            `json:"m_temp_celsius"`
	DaylightHours float64            `json:"m_temp_hours"`
	MinRunMinutes float64            `json:"minimum_run_minutes"`
	NotifyOnOpen  bool               `json:"notify_on_open"`
	Taps          []tapConfig        `json:"taps"`
	Durations     []durationOverride `json:"duration_overrides"`
}

type tapConfig struct {
	Name         string `json:"name"`
	Switch       string `json:"switch"`
	Start        string `json:"start_time"`
	Days         []int  `json:"days"`
	Queue        string `json:"queue_sensor"`
	ManualHelper string `json:"manual_duration_helper"`
	WeeklyHelper string `json:"weekly_duration_helper"`
	WaterTotal   string `json:"water_total"`
	TimeTotal    string `json:"time_total"`
}

type durationOverride struct {
	Tap    string   `json:"tap"`
	Manual *float64 `json:"manual_minutes"`
	Weekly *float64 `json:"weekly_minutes"`
}

const maxDurationMinutes = 24 * 60

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		cfg, err := decode(raw)
		if err != nil {
			return appdgo.AppSpec{}, err
		}
		a := &app{config: cfg, taps: make([]tapState, len(cfg.Taps))}
		dependencies := cfg.dependencies()
		var optional []string
		for _, entity := range []string{cfg.EVRateSensor, cfg.RainSensor} {
			if !slices.Contains(dependencies, entity) {
				dependencies = append(dependencies, entity)
				optional = append(optional, entity)
			}
		}
		historySources := []string{cfg.RainSensor}
		for _, tap := range cfg.Taps {
			historySources = append(historySources, tap.Switch, tap.Queue)
		}
		return appdgo.AppSpec{
			ID: id, Title: "Weather-based irrigation", ReadDependencies: dependencies,
			AllowUnavailableReadDependencies: optional, ObserveUnavailable: true,
			Initialize: a.initialize, PrepareConfig: a.prepareConfig, HTTP: a.handleHTTP,
			DashboardHistory: &appdgo.DashboardHistory{
				Version: 1, Source: strings.Join(historySources, "\x00"), Snapshot: a.snapshotHistory, Restore: a.restoreHistory,
			},
		}, nil
	})
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(dashboardAssets, "dashboard")
	if err != nil {
		panic(err)
	}
	return typ
}

func decode(raw json.RawMessage) (config, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return config{}, err
	}
	if cfg.EVRateSensor == "" {
		cfg.EVRateSensor = defaultEVRateSensor
	}
	if cfg.RainSensor == "" {
		cfg.RainSensor = defaultRainSensor
	}
	durations := make(map[string]durationOverride, len(cfg.Durations))
	for _, duration := range cfg.Durations {
		if _, exists := durations[duration.Tap]; exists {
			return config{}, fmt.Errorf("duplicate duration override for %q", duration.Tap)
		}
		durations[duration.Tap] = duration
	}
	names := make(map[string]bool, len(cfg.Taps))
	outputs := make(map[string]bool)
	for _, tap := range cfg.Taps {
		if strings.TrimSpace(tap.Name) != tap.Name || names[tap.Name] {
			return config{}, fmt.Errorf("tap names must be unique and have no surrounding whitespace: %q", tap.Name)
		}
		names[tap.Name] = true
		for _, entity := range []string{tap.Switch, tap.Queue, tap.TimeTotal, tap.WaterTotal} {
			if entity == "" {
				continue
			}
			if outputs[entity] {
				return config{}, fmt.Errorf("each tap output must be used once: %s", entity)
			}
			outputs[entity] = true
		}
		if tap.WaterTotal != "" && cfg.WaterMeter == "" {
			return config{}, fmt.Errorf("tap %s needs a shared water meter to record water usage", tap.Name)
		}
		if _, err := ada.ParseClock(tap.Start); err != nil {
			return config{}, fmt.Errorf("tap %s schedule: %w", tap.Name, err)
		}
		var seen [8]bool
		for _, day := range tap.Days {
			if day < 1 || day > 7 {
				return config{}, fmt.Errorf("tap %s weekday must be between 1 and 7: %d", tap.Name, day)
			}
			if seen[day] {
				return config{}, fmt.Errorf("tap %s repeats weekday %d", tap.Name, day)
			}
			seen[day] = true
		}
		duration := durations[tap.Name]
		if (tap.ManualHelper == "" && duration.Manual == nil) || (tap.WeeklyHelper == "" && duration.Weekly == nil) {
			return config{}, fmt.Errorf("tap %s needs manual and weekly durations from a helper or an override", tap.Name)
		}
	}
	for _, duration := range cfg.Durations {
		if !names[duration.Tap] || (duration.Manual == nil && duration.Weekly == nil) {
			return config{}, fmt.Errorf("duration override for %q must name a configured tap and set at least one duration", duration.Tap)
		}
	}
	if outputs[cfg.WaterMeter] {
		return config{}, fmt.Errorf("the shared water meter must be separate from tap queue sensors")
	}
	if outputs[cfg.Enabled] {
		return config{}, fmt.Errorf("the scheduled irrigation gate must be separate from tap switches")
	}
	return cfg, nil
}

func (cfg config) durationOverride(name string) durationOverride {
	for _, override := range cfg.Durations {
		if override.Tap == name {
			return override
		}
	}
	return durationOverride{}
}

func (cfg config) dependencies() []string {
	seen := make(map[string]bool)
	var entities []string
	add := func(entity string) {
		if entity != "" && !seen[entity] {
			entities = append(entities, entity)
			seen[entity] = true
		}
	}
	add(cfg.Enabled)
	add(cfg.WaterMeter)
	for _, tap := range cfg.Taps {
		for _, entity := range []string{tap.Switch, tap.Queue, tap.ManualHelper, tap.WeeklyHelper, tap.TimeTotal, tap.WaterTotal} {
			add(entity)
		}
	}
	return entities
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	cfg, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.config = cfg }, nil
}

func (tap tapConfig) weekdays() []time.Weekday {
	days := make([]time.Weekday, 0, len(tap.Days))
	for _, day := range tap.Days {
		days = append(days, time.Weekday(day-1))
	}
	return days
}
