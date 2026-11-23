package heatapp

import (
	"appdgo"
	"appdgo/ada"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type profile string

const (
	profileA profile = "a"
	profileB profile = "b"
	profileC profile = "c"
)

type mode string

const (
	cool mode = "cool"
	heat mode = "heat"
)

type Config struct {
	Switch       string              `json:"switch"`
	Input        string              `json:"input"`
	Enable       string              `json:"enable"`
	SensorInside string              `json:"sensor_inside"`
	Default      profile             `json:"default"`
	Schedule     *ada.ScheduleConfig `json:"schedule,omitempty"`
	Mode         mode                `json:"mode"`
	HalfBand     float64             `json:"half_band"`
	CoolA        float64             `json:"cool_a"`
	CoolB        float64             `json:"cool_b"`
	CoolC        float64             `json:"cool_c"`
	HeatA        float64             `json:"heat_a"`
	HeatB        float64             `json:"heat_b"`
	HeatC        float64             `json:"heat_c"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var config Config
		if err := appdgo.DecodeConfig(raw, &config); err != nil {
			return appdgo.AppSpec{}, err
		}
		return New(id, config)
	})
	if err != nil {
		panic(err)
	}
	return typ
}

func validProfile(p profile) bool {
	return p == profileA || p == profileB || p == profileC
}

func validate(config Config) error {
	for _, field := range []struct {
		name, entity, domain string
	}{
		{"switch", config.Switch, "switch"},
		{"input", config.Input, "input_boolean"},
		{"enable", config.Enable, "input_boolean"},
	} {
		domain, name, ok := strings.Cut(field.entity, ".")
		if !ok || domain != field.domain || name == "" {
			return fmt.Errorf("%s must be a %s entity", field.name, field.domain)
		}
	}
	if config.Input == config.Enable {
		return fmt.Errorf("input and enable must be different entities")
	}
	domain, name, ok := strings.Cut(config.SensorInside, ".")
	if !ok || name == "" || (domain != "sensor" && domain != "variable") {
		return fmt.Errorf("sensor_inside must be a sensor or variable entity")
	}
	if config.Mode != cool && config.Mode != heat {
		return fmt.Errorf("mode must be cool or heat")
	}
	if !validProfile(config.Default) {
		return fmt.Errorf("default must be profile a, b or c")
	}
	if config.HalfBand <= 0 || math.IsNaN(config.HalfBand) || math.IsInf(config.HalfBand, 0) {
		return fmt.Errorf("half_band must be a finite positive number")
	}
	for _, setpoint := range []float64{config.CoolA, config.CoolB, config.CoolC, config.HeatA, config.HeatB, config.HeatC} {
		if math.IsNaN(setpoint) || math.IsInf(setpoint+config.HalfBand, 0) || math.IsInf(setpoint-config.HalfBand, 0) ||
			setpoint-config.HalfBand >= setpoint || setpoint+config.HalfBand <= setpoint {
			return fmt.Errorf("each setpoint must have finite and distinct lower and upper thresholds")
		}
	}
	if config.Schedule != nil {
		validated, err := config.Schedule.Validated()
		if err != nil {
			return err
		}
		for _, rule := range validated.Rules {
			if !validProfile(profile(rule.Mode)) {
				return fmt.Errorf("schedule profile %q must be a, b or c", rule.Mode)
			}
		}
	}
	return nil
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	if config.Schedule != nil {
		copy := *config.Schedule
		copy.Rules = append([]ada.Rule(nil), copy.Rules...)
		config.Schedule = &copy
	}
	a := &app{config: config, phase: idle}
	return appdgo.AppSpec{
		ID: id, Title: "HeatApp",
		ReadDependencies:   []string{config.Switch, config.Input, config.Enable, config.SensorInside},
		ObserveUnavailable: true,
		Initialize:         a.initialize,
		PrepareConfig:      a.prepareConfig,
		HTTP:               a.tuningContext,
		Recreate:           func() (appdgo.AppSpec, error) { return New(id, config) },
	}, nil
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	var next Config
	if err := appdgo.DecodeConfig(raw, &next); err != nil {
		return nil, err
	}
	if err := validate(next); err != nil {
		return nil, err
	}
	return func() { a.config = next }, nil
}

func (c Config) setpoint(p profile) float64 {
	if c.Mode == heat {
		switch p {
		case profileB:
			return c.HeatB
		case profileC:
			return c.HeatC
		default:
			return c.HeatA
		}
	}
	switch p {
	case profileB:
		return c.CoolB
	case profileC:
		return c.CoolC
	default:
		return c.CoolA
	}
}
