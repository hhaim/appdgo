// Package simprofile prepares a new simulation database through public runtime APIs.
package simprofile

import (
	"appdgo"
	"appdgo/internal/hasssim"
	"context"
	"encoding/json"
	"fmt"
	"time"
)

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
	for _, in := range []appdgo.InstanceInput{
		{ID: "sim-event", Type: "event-service", Name: "Sim event → kitchen light", Enabled: true, Config: json.RawMessage(`{"event_type":"appdgo_activate","entity_id":"light.kitchen","domain":"light","service":"turn_on"}`)},
		{ID: "sim-timer", Type: "simple-timer-off", Name: "Sim boiler timer", Enabled: true, Config: json.RawMessage(`{"input_start":"input_boolean.start","input_time":"input_number.minutes","switchs":["switch.boiler"]}`)},
	} {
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
