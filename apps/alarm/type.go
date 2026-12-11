// Package alarm implements presence- and PIR-based home alarm policies.
package alarm

import (
	"appdgo"
	"bytes"
	"embed"
	"encoding/json"
	"io/fs"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var assets embed.FS

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, newSpec)
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(assets, "dashboard")
	if err != nil {
		panic(err)
	}
	return typ
}

func newSpec(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
	// Existing preview instances intentionally have an empty configuration.
	if bytes.Equal(bytes.TrimSpace(raw), []byte("{}")) {
		return appdgo.AppSpec{
			ID: id, Initialize: func(*appdgo.AppContext) error { return nil }, HTTP: previewHTTP,
			Recreate: func() (appdgo.AppSpec, error) { return newSpec(id, raw) },
		}, nil
	}
	cfg, err := decodeConfig(raw)
	if err != nil {
		return appdgo.AppSpec{}, err
	}
	return configuredSpec(id, cfg), nil
}

func configuredSpec(id string, cfg configuration) appdgo.AppSpec {
	a := &alarmApp{
		cfg: cfg, history: map[string][]zoneChange{},
		day:   policyState{mode: armedDay, maskedZones: map[string]bool{}},
		night: policyState{mode: armedNight, maskedZones: map[string]bool{}},
	}
	var historySources []string
	for _, zone := range cfg.zoneIDs {
		historySources = append(historySources, "", zone)
		historySources = append(historySources, cfg.Zones[zone].PIRs...)
	}
	return appdgo.AppSpec{
		ID: id, ReadDependencies: cfg.entities,
		AllowUnavailableInputs: true,
		Initialize:             a.initialize, HTTP: a.handleHTTP, PrepareConfig: a.prepareConfig,
		DashboardHistory: &appdgo.DashboardHistory{
			Version: 1, Source: strings.Join(historySources, "\x00"), Snapshot: a.snapshotHistory, Restore: a.restoreHistory,
		},
		Recreate: func() (appdgo.AppSpec, error) { return configuredSpec(id, cfg), nil },
	}
}

func (a *alarmApp) prepareConfig(raw json.RawMessage) (func(), error) {
	next, err := decodeConfig(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.cfg.Notifications = next.Notifications }, nil
}
