package lightapp

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/internal/model"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	LuxSensor       string             `json:"lux_sensor"`
	Output          string             `json:"output"`
	Schedule        ada.ScheduleConfig `json:"schedule"`
	TurnOnBelowLux  int                `json:"turn_on_below_lux"`
	TurnOffAboveLux int                `json:"turn_off_above_lux"`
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
	return typ
}

func decode(raw json.RawMessage) (config, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return config{}, err
	}
	if !model.ValidEntity(cfg.LuxSensor) || !strings.HasPrefix(cfg.LuxSensor, "sensor.") {
		return config{}, fmt.Errorf("lux_sensor must be a sensor entity")
	}
	domain, _, _ := strings.Cut(cfg.Output, ".")
	if !model.ValidEntity(cfg.Output) || (domain != "light" && domain != "switch" && domain != "group") {
		return config{}, fmt.Errorf("output must be a light, switch or group entity")
	}
	if cfg.TurnOnBelowLux < 0 || cfg.TurnOnBelowLux >= cfg.TurnOffAboveLux {
		return config{}, fmt.Errorf("lux thresholds must satisfy 0 <= turn_on_below_lux < turn_off_above_lux")
	}
	schedule, err := cfg.Schedule.Validated()
	if err != nil {
		return config{}, fmt.Errorf("schedule: %w", err)
	}
	cfg.Schedule = schedule
	return cfg, nil
}

func newSpec(id string, cfg config) appdgo.AppSpec {
	a := &app{config: cfg, phase: waiting}
	return appdgo.AppSpec{
		ID: id, Title: "Scheduled light control",
		ReadDependencies:       []string{cfg.LuxSensor, cfg.Output},
		AllowUnavailableInputs: true,
		Initialize:             a.initialize,
		PrepareConfig:          a.prepareConfig,
		Recreate: func() (appdgo.AppSpec, error) {
			return newSpec(id, cfg), nil
		},
	}
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	next, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return func() {
		a.config.TurnOnBelowLux = next.TurnOnBelowLux
		a.config.TurnOffAboveLux = next.TurnOffAboveLux
	}, nil
}
