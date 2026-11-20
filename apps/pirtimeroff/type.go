package pirtimeroff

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
	Entity          string              `json:"entity"`
	PIREntities     []string            `json:"pir_entities,omitempty"`
	DurationMinutes int                 `json:"duration_minutes"`
	PIRSchedule     *ada.ScheduleConfig `json:"pir_schedule,omitempty"`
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
	parts := strings.Split(config.Entity, ".")
	if len(parts) != 2 || parts[1] == "" || (parts[0] != "light" && parts[0] != "switch" && parts[0] != "climate") {
		return fmt.Errorf("entity must be one light, switch or climate entity")
	}
	if config.DurationMinutes < 15 || config.DurationMinutes > 30 {
		return fmt.Errorf("duration_minutes must be between 15 and 30")
	}
	for _, entity := range config.PIREntities {
		domain, name, ok := strings.Cut(entity, ".")
		if !ok || name == "" || (domain != "binary_sensor" && domain != "group") {
			return fmt.Errorf("PIR entities must be binary sensors or PIR groups")
		}
	}
	if config.PIRSchedule != nil {
		if _, err := config.PIRSchedule.Validated(); err != nil {
			return err
		}
		for _, rule := range config.PIRSchedule.Rules {
			if rule.Start.Day == 0 || rule.End.Day == 0 {
				return fmt.Errorf("pir_schedule must use weekly windows (days 1–7)")
			}
		}
	}
	return nil
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	config.PIREntities = append([]string(nil), config.PIREntities...)
	if config.PIRSchedule != nil {
		copy := *config.PIRSchedule
		copy.Rules = append([]ada.Rule(nil), copy.Rules...)
		config.PIRSchedule = &copy
	}
	a := &app{config: config, phase: "idle"}
	dependencies := []string{config.Entity, appdgo.HebcalEntity}
	seen := map[string]bool{config.Entity: true, appdgo.HebcalEntity: true}
	for _, entity := range config.PIREntities {
		if !seen[entity] {
			dependencies = append(dependencies, entity)
			seen[entity] = true
		}
	}
	return appdgo.AppSpec{
		ID: id, Title: "PIR timer off", ReadDependencies: dependencies,
		ObserveUnavailable: true,
		Initialize:         a.initialize, HTTP: a.handleHTTP, PrepareConfig: a.prepareConfig,
		Recreate: func() (appdgo.AppSpec, error) { return New(id, config) },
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
