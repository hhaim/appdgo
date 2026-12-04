package inverteracapp

import (
	"appdgo"
	"appdgo/ada"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

var entityID = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_]+$`)

type comfortBand struct {
	Midpoint float64 `json:"midpoint"`
	HalfBand float64 `json:"half_band"`
	Setpoint float64 `json:"setpoint"`
}

type profile struct {
	Name string      `json:"name"`
	Cool comfortBand `json:"cool"`
	Heat comfortBand `json:"heat"`
}

type config struct {
	ClimateEntity        string              `json:"climate_entity"`
	Input                string              `json:"input"`
	Enable               string              `json:"enable"`
	SensorInside         string              `json:"sensor_inside"`
	SensorOutside        string              `json:"sensor_outside"`
	SensorInsideSources  []string            `json:"sensor_inside_sources,omitempty"`
	SensorOutsideSources []string            `json:"sensor_outside_sources,omitempty"`
	Default              string              `json:"default"`
	Schedule             *ada.ScheduleConfig `json:"schedule,omitempty"`
	RecheckMinutes       int                 `json:"recheck_minutes"`
	OffPauseMinutes      int                 `json:"off_pause_minutes"`
	SensorMaxAgeMinutes  int                 `json:"sensor_max_age_minutes"`
	Profiles             []profile           `json:"profiles"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		cfg, err := decode(raw)
		if err != nil {
			return appdgo.AppSpec{}, err
		}
		return newSpec(id, cfg), nil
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
	return cfg, cfg.validate()
}

func (cfg config) validate() error {
	for _, field := range []struct {
		name, entity string
		domains      []string
	}{
		{"climate_entity", cfg.ClimateEntity, []string{"climate"}},
		{"input", cfg.Input, []string{"input_boolean"}},
		{"enable", cfg.Enable, []string{"input_boolean"}},
		{"sensor_inside", cfg.SensorInside, []string{"sensor", "variable"}},
		{"sensor_outside", cfg.SensorOutside, []string{"sensor", "variable"}},
	} {
		domain, _, _ := strings.Cut(field.entity, ".")
		if !entityID.MatchString(field.entity) || !slices.Contains(field.domains, domain) {
			return fmt.Errorf("%s must be a %s entity", field.name, strings.Join(field.domains, " or "))
		}
	}
	if cfg.Input == cfg.Enable || cfg.SensorInside == cfg.SensorOutside {
		return fmt.Errorf("manual and enable helpers must differ, and indoor and outdoor sensors must differ")
	}
	for _, source := range append(slices.Clone(cfg.SensorInsideSources), cfg.SensorOutsideSources...) {
		if !entityID.MatchString(source) || !strings.HasPrefix(source, "sensor.") || source == cfg.SensorInside || source == cfg.SensorOutside {
			return fmt.Errorf("heat-index sources must be sensor entities distinct from the heat-index entities")
		}
	}
	for _, minutes := range []int{cfg.RecheckMinutes, cfg.OffPauseMinutes, cfg.SensorMaxAgeMinutes} {
		if minutes < 1 || minutes > 1440 {
			return fmt.Errorf("run time, OFF pause and maximum sensor age must be between 1 and 1440 minutes")
		}
	}
	seen := make(map[string]bool, len(cfg.Profiles))
	for _, p := range cfg.Profiles {
		if p.Name == "" || len(p.Name) > 128 || strings.TrimSpace(p.Name) != p.Name || seen[p.Name] {
			return fmt.Errorf("profile names must be nonempty, unique and at most 128 bytes: %q", p.Name)
		}
		seen[p.Name] = true
		for _, band := range []comfortBand{p.Cool, p.Heat} {
			if band.HalfBand <= 0 || !finite(band.Setpoint) || band.Setpoint <= 0 ||
				!finite(band.Midpoint-band.HalfBand) || !finite(band.Midpoint+band.HalfBand) ||
				band.Midpoint-band.HalfBand >= band.Midpoint || band.Midpoint+band.HalfBand <= band.Midpoint {
				return fmt.Errorf("profile %q requires finite, distinct band edges and positive setpoints", p.Name)
			}
		}
		if p.Heat.Midpoint-p.Heat.HalfBand >= p.Cool.Midpoint+p.Cool.HalfBand {
			return fmt.Errorf("profile %q heating start must be below its cooling start", p.Name)
		}
	}
	if !seen[cfg.Default] {
		return fmt.Errorf("manual profile %q is not configured", cfg.Default)
	}
	if cfg.Schedule != nil {
		valid, err := cfg.Schedule.Validated()
		if err != nil {
			return err
		}
		for _, rule := range valid.Rules {
			if !seen[rule.Mode] {
				return fmt.Errorf("scheduled profile %q is not configured", rule.Mode)
			}
		}
	}
	return nil
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func newSpec(id string, cfg config) appdgo.AppSpec {
	a := &app{config: cfg, phase: idle, scheduleRule: -1}
	sensors := []string{cfg.SensorInside, cfg.SensorOutside}
	for _, source := range append(slices.Clone(cfg.SensorInsideSources), cfg.SensorOutsideSources...) {
		if !slices.Contains(sensors, source) {
			sensors = append(sensors, source)
		}
	}
	return appdgo.AppSpec{
		ID: id, Title: "Inverter AC", ReadDependencies: append([]string{cfg.ClimateEntity, cfg.Input, cfg.Enable}, sensors...),
		AllowUnavailableReadDependencies: sensors, ObserveUnavailable: true,
		Initialize: a.initialize, PrepareConfig: a.prepareConfig, HTTP: a.handleHTTP,
		DashboardHistory: &appdgo.DashboardHistory{
			Version: 1, Source: strings.Join([]string{cfg.ClimateEntity, cfg.SensorInside, cfg.SensorOutside}, "\x00"),
			Snapshot: a.history.snapshot, Restore: a.history.restore,
		},
		Recreate: func() (appdgo.AppSpec, error) { return newSpec(id, cfg), nil },
	}
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	cfg, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.config = cfg }, nil
}

func minutes(value int) time.Duration { return time.Duration(value) * time.Minute }
