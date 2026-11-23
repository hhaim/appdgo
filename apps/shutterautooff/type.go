package shutterautooff

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/internal/model"
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	Output       string             `json:"output"`
	EnableEntity string             `json:"enable_entity"`
	Schedule     ada.ScheduleConfig `json:"schedule"`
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
	if !model.ValidEntity(cfg.Output) || len(cfg.Output) < len("group.") || cfg.Output[:len("group.")] != "group." {
		return config{}, fmt.Errorf("output must be a group entity")
	}
	if !model.ValidEntity(cfg.EnableEntity) || len(cfg.EnableEntity) < len("input_boolean.") || cfg.EnableEntity[:len("input_boolean.")] != "input_boolean." {
		return config{}, fmt.Errorf("enable_entity must be an input_boolean entity")
	}
	schedule, err := cfg.Schedule.Validated()
	if err != nil {
		return config{}, fmt.Errorf("schedule: %w", err)
	}
	for i, rule := range schedule.Rules {
		if rule.Start.Day != 0 || rule.End.Day != 0 {
			return config{}, fmt.Errorf("schedule rule %d must use day 0 Hebcal event-template endpoints", i)
		}
	}
	// Match the legacy disable_startup behavior regardless of the generic
	// Schedule@1 editor's startup checkbox. The app waits for the next edge.
	schedule.DisableStartup = true
	cfg.Schedule = schedule
	return cfg, nil
}

func newSpec(id string, cfg config) appdgo.AppSpec {
	a := &app{config: cfg, phase: waiting}
	return appdgo.AppSpec{
		ID: id, Title: "Shutter auto off",
		ReadDependencies:   []string{cfg.Output, cfg.EnableEntity},
		ObserveUnavailable: true,
		Initialize:         a.initialize,
		Recreate: func() (appdgo.AppSpec, error) {
			return newSpec(id, cfg), nil
		},
	}
}
