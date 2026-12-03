// Package simprofile prepares a new simulation database through public runtime APIs.
package simprofile

import (
	"appdgo"
	"appdgo/internal/hasssim"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed instances.yaml
var instanceManifest []byte

type manifest struct {
	Instances []struct {
		ID            string         `yaml:"id"`
		Name          string         `yaml:"name"`
		Type          string         `yaml:"type"`
		Enabled       bool           `yaml:"enabled"`
		SchemaVersion int            `yaml:"schema_version"`
		Config        map[string]any `yaml:"config"`
	} `yaml:"instances"`
}

// Bootstrap seeds only an unconfigured database. Saved settings and configured
// instances are left alone on later launches, including disabled/deleted demos.
func Bootstrap(ctx context.Context, r *appdgo.Runtime, url, token, timezone string) error {
	snap, err := r.Snapshot(ctx)
	if err != nil {
		return err
	}
	if snap.Settings.Revision != 0 {
		return nil
	}
	existing := map[string]bool{}
	for _, e := range snap.Entities {
		existing[e.ID] = true
	}
	for _, state := range hasssim.SeedStates() {
		if existing[state.EntityID] {
			continue
		}
		id, err := r.SaveEntity(ctx, appdgo.Entity{ID: state.EntityID, Name: state.Attributes["friendly_name"].(string)})
		if err != nil {
			return err
		}
		if err := wait(ctx, r, id); err != nil {
			return err
		}
	}
	raw, err := r.AppInstances(ctx)
	if err != nil {
		return err
	}
	var instances []appdgo.AppConfig
	if err := json.Unmarshal(raw, &instances); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, a := range instances {
		known[a.ID] = true
	}
	var seed manifest
	decoder := yaml.NewDecoder(bytes.NewReader(instanceManifest))
	decoder.KnownFields(true)
	if err := decoder.Decode(&seed); err != nil {
		return fmt.Errorf("decode simulator app manifest: %w", err)
	}
	for _, entry := range seed.Instances {
		config, err := json.Marshal(entry.Config)
		if err != nil {
			return fmt.Errorf("encode simulator app %s config: %w", entry.ID, err)
		}
		in := appdgo.InstanceInput{
			ID: entry.ID, Type: entry.Type, Name: entry.Name, Enabled: entry.Enabled,
			SchemaVersion: entry.SchemaVersion, Config: config,
		}
		if known[in.ID] {
			continue
		}
		id, err := r.SaveInstance(ctx, in, true)
		if err != nil {
			return err
		}
		if err := wait(ctx, r, id); err != nil {
			return err
		}
		known[in.ID] = true
	}
	id, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: url, AccessToken: &token, Timezone: timezone})
	if err != nil {
		return err
	}
	return wait(ctx, r, id)
}

func wait(ctx context.Context, r *appdgo.Runtime, id string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		op, err := r.Operation(ctx, id)
		if err != nil {
			return err
		}
		if op.FinishedAt != nil {
			if op.Status != "completed" {
				return fmt.Errorf("simulation setup %s: %s %s", op.Kind, op.Status, op.Error)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
