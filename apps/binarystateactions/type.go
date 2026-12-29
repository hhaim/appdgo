package binarystateactions

import (
	"appdgo"
	"appdgo/internal/model"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type transition string

const (
	offToOn transition = "off_to_on"
	onToOff transition = "on_to_off"
	anyEdge transition = "any"
)

type config struct {
	TriggerEntity   string        `json:"trigger_entity"`
	Transition      transition    `json:"transition"`
	TurnOffEntities []string      `json:"turn_off_entities"`
	TurnOnEntities  []string      `json:"turn_on_entities"`
	PauseForHebcal  bool          `json:"pause_for_hebcal"`
	NotifyIf        *notification `json:"notify_if"`
}

type notification struct {
	EntityID string `json:"entity_id"`
	State    string `json:"state"`
	Message  string `json:"message"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		cfg := config{PauseForHebcal: true}
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		if err := cfg.validate(); err != nil {
			return appdgo.AppSpec{}, err
		}
		return newSpec(id, cfg), nil
	})
	if err != nil {
		panic(err)
	}
	return typ
}

func (cfg config) validate() error {
	if !model.ValidEntity(cfg.TriggerEntity) {
		return fmt.Errorf("trigger_entity must be a Home Assistant entity ID")
	}
	switch cfg.Transition {
	case offToOn, onToOff, anyEdge:
	default:
		return fmt.Errorf("transition must be off_to_on, on_to_off or any")
	}
	seen := make(map[string]bool, len(cfg.TurnOffEntities)+len(cfg.TurnOnEntities))
	for _, entity := range slices.Concat(cfg.TurnOffEntities, cfg.TurnOnEntities) {
		if !model.ValidEntity(entity) {
			return fmt.Errorf("target %q must be a Home Assistant entity ID", entity)
		}
		if seen[entity] {
			return fmt.Errorf("target %q appears more than once in the action lists", entity)
		}
		seen[entity] = true
	}
	if rule := cfg.NotifyIf; rule != nil {
		if !model.ValidEntity(rule.EntityID) || strings.TrimSpace(rule.State) == "" || strings.TrimSpace(rule.Message) == "" {
			return fmt.Errorf("notify_if requires an entity ID, expected state and message")
		}
	}
	return nil
}

func newSpec(id string, cfg config) appdgo.AppSpec {
	dependencies := []string{cfg.TriggerEntity}
	if cfg.PauseForHebcal && cfg.TriggerEntity != appdgo.HebcalEntity {
		dependencies = append(dependencies, appdgo.HebcalEntity)
	}
	if rule := cfg.NotifyIf; rule != nil && !slices.Contains(dependencies, rule.EntityID) {
		dependencies = append(dependencies, rule.EntityID)
	}
	a := &app{config: cfg}
	return appdgo.AppSpec{
		ID: id, Title: "Binary state actions",
		ReadDependencies: dependencies, AllowUnavailableInputs: true,
		Initialize: a.initialize,
		Recreate:   func() (appdgo.AppSpec, error) { return newSpec(id, cfg), nil },
	}
}
