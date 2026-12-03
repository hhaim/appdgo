package humidityswitch

import (
	"appdgo"
	"appdgo/ada"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

type Config struct {
	Switch             string  `json:"switch"`
	Sensor             string  `json:"sensor"`
	BaseSensor         string  `json:"base_sensor"`
	Enable             string  `json:"enable"`
	InputStart         float64 `json:"input_start"`
	InputStop          float64 `json:"input_stop"`
	BaselineStartRatio float64 `json:"baseline_start_ratio"`
	BaselineStopRatio  float64 `json:"baseline_stop_ratio"`
	MaxTimeMinutes     int     `json:"max_time_minutes"`
	CooldownMinutes    int     `json:"cooldown_minutes"`
	QuietStart         string  `json:"quiet_start"`
	QuietEnd           string  `json:"quiet_end"`
	NotifyService      string  `json:"notify_service,omitempty"`
}

var entityID = regexp.MustCompile(`^[a-z][a-z0-9_]*\.[a-z0-9_]+$`)
var serviceID = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		config, err := decode(raw)
		if err != nil {
			return appdgo.AppSpec{}, err
		}
		return New(id, config)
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

func decode(raw json.RawMessage) (Config, error) {
	var config Config
	if err := appdgo.DecodeConfig(raw, &config); err != nil {
		return Config{}, err
	}
	return config, validate(config)
}

func validate(config Config) error {
	for _, field := range []struct{ name, value, domain string }{
		{"switch", config.Switch, "switch"},
		{"sensor", config.Sensor, "sensor"},
		{"base_sensor", config.BaseSensor, "sensor"},
		{"enable", config.Enable, "input_boolean"},
	} {
		if !entityID.MatchString(field.value) || !strings.HasPrefix(field.value, field.domain+".") {
			return fmt.Errorf("%s must be a %s entity", field.name, field.domain)
		}
	}
	if config.Sensor == config.BaseSensor {
		return fmt.Errorf("sensor and base_sensor must be different entities")
	}
	if math.IsNaN(config.InputStart) || math.IsInf(config.InputStart, 0) || math.IsNaN(config.InputStop) || math.IsInf(config.InputStop, 0) || config.InputStart <= config.InputStop || config.InputStop < 0 || config.InputStart > 100 {
		return fmt.Errorf("input_start and input_stop must be within 0–100 and input_start must exceed input_stop")
	}
	for _, field := range []struct {
		name  string
		value float64
	}{
		{"baseline_start_ratio", config.BaselineStartRatio},
		{"baseline_stop_ratio", config.BaselineStopRatio},
	} {
		if math.IsNaN(field.value) || math.IsInf(field.value, 0) || field.value < 1 || field.value > 2 {
			return fmt.Errorf("%s must be between 1 and 2", field.name)
		}
	}
	if config.BaselineStartRatio <= config.BaselineStopRatio {
		return fmt.Errorf("baseline_start_ratio must exceed baseline_stop_ratio")
	}
	if config.MaxTimeMinutes < 1 || config.MaxTimeMinutes > 1440 {
		return fmt.Errorf("max_time_minutes must be between 1 and 1440")
	}
	if config.CooldownMinutes < 1 || config.CooldownMinutes > 1440 {
		return fmt.Errorf("cooldown_minutes must be between 1 and 1440")
	}
	start, err := ada.ParseClock(config.QuietStart)
	if err != nil {
		return fmt.Errorf("quiet_start: %w", err)
	}
	end, err := ada.ParseClock(config.QuietEnd)
	if err != nil {
		return fmt.Errorf("quiet_end: %w", err)
	}
	if start == end {
		return fmt.Errorf("quiet_start and quiet_end must differ")
	}
	if config.NotifyService != "" {
		domain, service, ok := strings.Cut(config.NotifyService, "/")
		if !ok || !serviceID.MatchString(domain) || !serviceID.MatchString(service) {
			return fmt.Errorf("notify_service must use domain/service form")
		}
	}
	return nil
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	a := &app{config: config, phase: disabled}
	dependencies := []string{config.Switch, config.Sensor, config.BaseSensor, config.Enable, appdgo.HebcalEntity}
	return appdgo.AppSpec{
		ID: id, Title: "Humidity switch", ReadDependencies: dependencies,
		ObserveUnavailable: true, Initialize: a.initialize, PrepareConfig: a.prepareConfig,
		DashboardHistory: &appdgo.DashboardHistory{
			Version: 1, Source: strings.Join([]string{config.Switch, config.Sensor, config.BaseSensor}, "\x00"),
			Snapshot: a.history.snapshot, Restore: a.history.restore,
		},
		HTTP:     a.handleHTTP,
		Recreate: func() (appdgo.AppSpec, error) { return New(id, config) },
	}, nil
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	next, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.config = next }, nil
}
