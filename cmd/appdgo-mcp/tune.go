package main

import (
	"appdgo"
	"appdgo/internal/model"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (b *bridge) request(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, body)
	if err != nil {
		return err
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AppdGo", "1")
	}
	if b.password != "" {
		req.SetBasicAuth("admin", b.password)
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct{ Error string }
		json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&failure)
		if failure.Error != "" {
			return fmt.Errorf("AppDGo returned %d: %s", resp.StatusCode, failure.Error)
		}
		return fmt.Errorf("AppDGo returned %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(output)
}

func (b *bridge) plan(ctx context.Context, app model.AppConfig, direction, mode, profile string) (tunePlan, json.RawMessage, error) {
	var delta float64
	switch direction {
	case "warmer":
		delta = 1
	case "cooler":
		delta = -1
	default:
		return tunePlan{}, nil, errors.New("direction must be warmer or cooler")
	}

	var config map[string]any
	decoder := json.NewDecoder(bytes.NewReader(app.Config))
	decoder.UseNumber()
	if err := decoder.Decode(&config); err != nil {
		return tunePlan{}, nil, err
	}
	if app.Enabled && (mode == "" || profile == "") {
		var live struct{ Mode, Profile string }
		err := b.request(ctx, http.MethodGet, "/api/apps/"+url.PathEscape(app.ID)+"/tuning-context", nil, &live)
		if err == nil {
			if mode == "" {
				mode = live.Mode
			}
			if profile == "" {
				profile = live.Profile
			}
		}
	}
	if mode == "" && app.Type == "heat-app" {
		mode, _ = config["mode"].(string)
	}
	if mode != "cool" && mode != "heat" {
		return tunePlan{}, nil, errors.New("ask which temperature slider to tune: cooling or heating")
	}
	if profile == "" && config["schedule"] == nil {
		profile, _ = config["default"].(string)
	}

	values, key, rangeKey, effect, err := setpointField(app.Type, config, mode, profile)
	if err != nil {
		return tunePlan{}, nil, err
	}
	value, ok := values[key].(json.Number)
	if !ok {
		return tunePlan{}, nil, errors.New("the selected configuration has no numeric setpoint")
	}
	before, err := value.Float64()
	if err != nil {
		return tunePlan{}, nil, err
	}
	after := before + delta
	minimum, maximum, err := b.sliderRange(ctx, app, key, rangeKey)
	if err != nil {
		return tunePlan{}, nil, err
	}
	if after < minimum || after > maximum || after == before {
		return tunePlan{}, nil, fmt.Errorf("the slider is at %g°C. A change to %g°C falls outside the slider range of %g–%g°C or cannot be represented", before, after, minimum, maximum)
	}
	if !app.Enabled {
		effect = "The automation is disabled. The setting will take effect after it is enabled. " + effect
	}
	label := "Cooling setpoint"
	if mode == "heat" {
		label = "Heating setpoint"
	}
	out := tunePlan{
		AppID: app.ID, AppName: app.Name, Slider: label, Direction: direction, Mode: mode, Profile: profile,
		Revision: app.Revision, Before: before, After: after, Unit: "°C", Effect: effect, CanTune: b.canTune(app.ID),
		Message: fmt.Sprintf("%s, profile %s: %s is saved at %g°C. Proposed setting is %g°C. %s", app.Name, profile, label, before, after, effect),
	}
	values[key] = after
	updated, err := json.Marshal(config)
	return out, updated, err
}

func setpointField(appType string, config map[string]any, mode, profile string) (values map[string]any, key, rangeKey, effect string, err error) {
	if appType == "heat-app" {
		if profile != "a" && profile != "b" && profile != "c" {
			return nil, "", "", "", errors.New("ask which HeatApp profile to tune: a, b or c")
		}
		key := mode + "_" + profile
		return config, key, key, "HeatApp uses the new threshold on its next evaluation for this mode and profile.", nil
	}
	profiles, _ := config["profiles"].([]any)
	choices := make([]string, 0, len(profiles))
	for _, item := range profiles {
		entry, _ := item.(map[string]any)
		name, _ := entry["name"].(string)
		choices = append(choices, name)
		if name == profile {
			band, _ := entry[mode].(map[string]any)
			return band, "setpoint", "profiles[]." + mode + ".setpoint", "The AC uses the new target the next time it starts in this mode and profile.", nil
		}
	}
	return nil, "", "", "", fmt.Errorf("ask which Inverter AC profile to tune: %s", strings.Join(choices, ", "))
}

func (b *bridge) sliderRange(ctx context.Context, app model.AppConfig, key, rangeKey string) (float64, float64, error) {
	if bounds, ok := app.SliderRanges[rangeKey]; ok {
		return bounds.Min, bounds.Max, nil
	}
	var types []appdgo.AppType
	if err := b.request(ctx, http.MethodGet, "/api/app-types", nil, &types); err != nil {
		return 0, 0, err
	}
	for _, typ := range types {
		if typ.ID != app.Type {
			continue
		}
		fields := typ.Fields
		if app.Type == "inverter-ac-app" {
			fields = typ.Types["ComfortBand"].Fields
		}
		for _, field := range fields {
			if field.Name == key && field.Min != nil && field.Max != nil {
				return *field.Min, *field.Max, nil
			}
		}
	}
	return 0, 0, errors.New("the selected slider range is unavailable")
}

func (b *bridge) apply(ctx context.Context, in applyInput) (appliedTune, error) {
	if !b.canTune(in.AppID) {
		return appliedTune{}, errors.New("tuning is disabled for this instance")
	}
	if in.Mode == "" || in.Profile == "" || in.Revision < 1 {
		return appliedTune{}, errors.New("use the exact mode, profile and revision returned by preview_tune")
	}
	app, err := b.findApp(ctx, in.AppID, true)
	if err != nil {
		return appliedTune{}, err
	}
	if app.Revision != in.Revision {
		return appliedTune{}, errors.New("the automation changed after the preview. Preview again before applying")
	}
	plan, updated, err := b.plan(ctx, app, in.Direction, in.Mode, in.Profile)
	if err != nil {
		return appliedTune{}, err
	}
	result, err := b.saveConfig(ctx, app, updated)
	if err != nil {
		return appliedTune{}, err
	}
	out := appliedTune{tunePlan: plan, saveResult: result}
	if result.Status == "restart_required" {
		out.Effect = "The saved configuration takes effect after the app restarts. " + out.Effect
	}
	out.Message = result.message(fmt.Sprintf("%s changed from %g°C to %g°C. %s", plan.Slider, plan.Before, plan.After, out.Effect))
	return out, nil
}

type saveResult struct {
	OperationID     string `json:"operation_id,omitempty"`
	Status          string `json:"status"`
	SavedRevision   int64  `json:"saved_revision,omitempty"`
	AppliedRevision int64  `json:"applied_revision,omitempty"`
	Error           string `json:"error,omitempty"`
}

func (r saveResult) message(saved string) string {
	switch r.Status {
	case "saved", "restart_required", "unchanged":
		return saved
	case "pending":
		return "AppDGo accepted the change. The save is still unverified."
	default:
		return fmt.Sprintf("AppDGo reported %s. %s", r.Status, r.Error)
	}
}

func (b *bridge) saveConfig(ctx context.Context, app model.AppConfig, updated json.RawMessage) (saveResult, error) {
	input := appdgo.InstanceInput{
		ID: app.ID, Type: app.Type, Name: app.Name, RoomName: app.RoomName, Tags: app.Tags,
		SliderRanges: app.SliderRanges, Enabled: app.Enabled, ExpectedRevision: app.Revision,
		SchemaVersion: app.SchemaVersion, Config: updated,
	}
	var admitted struct {
		ID string `json:"operation_id"`
	}
	if err := b.request(ctx, http.MethodPut, "/api/app-instances/"+url.PathEscape(app.ID), input, &admitted); err != nil {
		return saveResult{}, fmt.Errorf("could not verify the save request. Check the setting before retrying: %w", err)
	}

	out := saveResult{OperationID: admitted.ID, Status: "pending"}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var op model.Operation
		err := b.request(wait, http.MethodGet, "/api/operations/"+url.PathEscape(admitted.ID), nil, &op)
		if err == nil && op.FinishedAt != nil {
			if op.Status != "completed" {
				out.Status, out.Error = op.Status, op.Error
				return out, nil
			}
			var result struct {
				Saved           int64 `json:"saved_revision"`
				Applied         int64 `json:"applied_revision"`
				RestartRequired bool  `json:"restart_required"`
			}
			if json.Unmarshal(op.Result, &result) != nil || result.Saved <= app.Revision {
				return out, nil
			}
			out.SavedRevision, out.AppliedRevision = result.Saved, result.Applied
			out.Status = "saved"
			if result.RestartRequired {
				out.Status = "restart_required"
			}
			return out, nil
		}
		select {
		case <-wait.Done():
			return out, nil
		case <-ticker.C:
		}
	}
}
