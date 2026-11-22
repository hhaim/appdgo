package outdoorlampwithpir

import (
	"appdgo"
	"appdgo/ada"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type Config struct {
	Output       string             `json:"output"`
	Sensors      []string           `json:"sensors"`
	DelayMinutes int                `json:"delay_minutes"`
	AutoTurnOn   bool               `json:"auto_turn_on"`
	Schedule     ada.ScheduleConfig `json:"schedule"`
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

func validate(config Config) error {
	domain, name, ok := strings.Cut(config.Output, ".")
	if !ok || name == "" || (domain != "group" && domain != "light" && domain != "switch" && domain != "input_boolean") {
		return fmt.Errorf("output must be a group, light, switch or input_boolean entity")
	}
	if len(config.Sensors) == 0 {
		return fmt.Errorf("at least one PIR sensor is required")
	}
	for _, entity := range config.Sensors {
		domain, name, ok := strings.Cut(entity, ".")
		if !ok || name == "" || (domain != "binary_sensor" && domain != "group") {
			return fmt.Errorf("PIR sensors must be binary_sensor or group entities")
		}
	}
	if config.DelayMinutes < 1 || config.DelayMinutes > 120 {
		return fmt.Errorf("delay_minutes must be between 1 and 120")
	}
	if _, err := config.Schedule.Validated(); err != nil {
		return fmt.Errorf("schedule: %w", err)
	}
	return nil
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	sensors := make([]string, 0, len(config.Sensors))
	dependencies := []string{"sun.sun", appdgo.HebcalEntity}
	seen := map[string]bool{"sun.sun": true, appdgo.HebcalEntity: true}
	for _, entity := range config.Sensors {
		if !seen[entity] {
			dependencies = append(dependencies, entity)
			sensors = append(sensors, entity)
			seen[entity] = true
		}
	}
	config.Sensors = sensors
	config.Schedule.Rules = append([]ada.Rule(nil), config.Schedule.Rules...)
	app := &app{config: config}
	return appdgo.AppSpec{
		ID: id, Title: "Outdoor lamp with PIR", ReadDependencies: dependencies,
		ObserveUnavailable: true,
		Initialize:         app.initialize,
		PrepareConfig:      app.prepareConfig,
		Recreate: func() (appdgo.AppSpec, error) {
			return New(id, config)
		},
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
	return func() {
		// Entity and schedule fields are restart-applied by metadata. Tunables
		// are live-applied; an already-running timer keeps its current deadline.
		a.config.DelayMinutes = next.DelayMinutes
		a.config.AutoTurnOn = next.AutoTurnOn
	}, nil
}
