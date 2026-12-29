package pirtimeroff

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/internal/model"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type Config struct {
	Entity          string              `json:"entity,omitempty"`
	Entities        []string            `json:"entities,omitempty"`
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

func (config Config) outputEntities() []string {
	if config.Entity != "" {
		return []string{config.Entity}
	}
	return config.Entities
}

func validate(config Config) error {
	outputs := config.outputEntities()
	if len(outputs) == 0 || (config.Entity != "" && config.Entities != nil) {
		return fmt.Errorf("set either entity or a non-empty entities list")
	}
	seen := make(map[string]bool, len(outputs))
	for _, entity := range outputs {
		domain, _, _ := strings.Cut(entity, ".")
		if !model.ValidEntity(entity) || !slices.Contains([]string{"light", "switch", "climate", "group", "input_boolean"}, domain) {
			return fmt.Errorf("output %q must be a light, switch, climate, group or input_boolean entity", entity)
		}
		if seen[entity] {
			return fmt.Errorf("output %q appears more than once", entity)
		}
		seen[entity] = true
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
	config.Entities = slices.Clone(config.Entities)
	config.PIREntities = slices.Clone(config.PIREntities)
	if config.PIRSchedule != nil {
		copy := *config.PIRSchedule
		copy.Rules = append([]ada.Rule(nil), copy.Rules...)
		config.PIRSchedule = &copy
	}
	a := &app{config: config, phase: idle}
	var dependencies []string
	seen := map[string]bool{appdgo.HebcalEntity: true}
	for _, entity := range config.outputEntities() {
		a.outputs = append(a.outputs, output{entity: entity})
		dependencies = append(dependencies, entity)
		seen[entity] = true
	}
	dependencies = append(dependencies, appdgo.HebcalEntity)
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
