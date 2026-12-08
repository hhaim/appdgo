package boilermonitor

import (
	"appdgo"
	"appdgo/internal/model"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"time"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

const sunEntity = "sun.sun"

type mode string

const (
	electric mode = "electric"
	solar    mode = "solar"
)

type baseline struct {
	Mode               mode       `json:"mode"`
	Month              time.Month `json:"month"`
	Mean               float64    `json:"mean"`
	StandardDeviation  float64    `json:"standard_deviation"`
	DistinctDates      int        `json:"distinct_dates"`
	MeasurementVersion int        `json:"measurement_version"`
}

type inputs struct {
	Switch             string `json:"switch"`
	Temperature        string `json:"temperature"`
	WaterMeter         string `json:"water_meter"`
	CloudCover         string `json:"cloud_cover"`
	OutdoorTemperature string `json:"outdoor_temperature,omitempty"`
}

type config struct {
	inputs
	OutputPrefix string     `json:"output_prefix"`
	ElectricLow  *float64   `json:"electric_low_threshold"`
	SolarLow     *float64   `json:"solar_low_threshold"`
	Baselines    []baseline `json:"baselines"`
}

var outputPrefix = regexp.MustCompile(`^sensor\.boiler_monitor_[a-z0-9_]{1,50}$`)

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, newApp)
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(dashboardAssets, "dashboard")
	if err != nil {
		panic(err)
	}
	return typ
}

func decodeConfig(raw json.RawMessage) (config, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return cfg, err
	}
	if !outputPrefix.MatchString(cfg.OutputPrefix) {
		return cfg, fmt.Errorf("output_prefix must start with sensor.boiler_monitor_ and end with a lowercase sensor name")
	}
	seen := map[string]bool{cfg.output(electric): true, cfg.output(solar): true}
	for _, id := range cfg.dependencies() {
		if !model.ValidEntity(id) {
			return cfg, fmt.Errorf("measurement inputs must use valid entity IDs")
		}
		if seen[id] {
			return cfg, fmt.Errorf("measurement inputs and outputs must use distinct entities")
		}
		seen[id] = true
	}
	for _, low := range []*float64{cfg.ElectricLow, cfg.SolarLow} {
		if low != nil && !finite(*low) {
			return cfg, fmt.Errorf("low thresholds must be finite")
		}
	}
	type baselineKey struct {
		mode
		time.Month
	}
	months := make(map[baselineKey]bool)
	for _, entry := range cfg.Baselines {
		if (entry.Mode != electric && entry.Mode != solar) || entry.Month < time.January || entry.Month > time.December ||
			entry.MeasurementVersion != 1 || entry.DistinctDates < 20 || !finite(entry.Mean) ||
			entry.StandardDeviation < 0 || !finite(entry.Mean-2*entry.StandardDeviation) {
			return cfg, fmt.Errorf("baseline must use measurement version 1, at least 20 dates, and a finite low limit")
		}
		key := baselineKey{entry.Mode, entry.Month}
		if months[key] {
			return cfg, fmt.Errorf("duplicate baseline for %s month %d", entry.Mode, entry.Month)
		}
		months[key] = true
	}
	return cfg, nil
}

func newApp(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
	cfg, err := decodeConfig(raw)
	if err != nil {
		return appdgo.AppSpec{}, err
	}
	a := &monitor{config: cfg}
	return appdgo.AppSpec{
		ID: id, Title: "Boiler monitor", ReadDependencies: cfg.dependencies(),
		AllowUnavailableInputs: true,
		Initialize:             a.initialize, HTTP: a.status, PrepareConfig: a.prepareConfig,
		Recreate: func() (appdgo.AppSpec, error) { return newApp(id, raw) },
	}, nil
}

func (a *monitor) prepareConfig(raw json.RawMessage) (func(), error) {
	cfg, err := decodeConfig(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.config = cfg }, nil
}

func (cfg config) dependencies() []string {
	ids := []string{cfg.Switch, cfg.Temperature, cfg.WaterMeter, sunEntity, cfg.CloudCover}
	if cfg.OutdoorTemperature != "" {
		ids = append(ids, cfg.OutdoorTemperature)
	}
	return ids
}

func (cfg config) output(kind mode) string { return cfg.OutputPrefix + "_" + string(kind) }

func (cfg config) limits(kind mode, month time.Month) (mean, low *float64) {
	for _, entry := range cfg.Baselines {
		if entry.Mode == kind && entry.Month == month {
			value := entry.Mean - 2*entry.StandardDeviation
			mean, low = &entry.Mean, &value
			break
		}
	}
	override := cfg.ElectricLow
	if kind == solar {
		override = cfg.SolarLow
	}
	if override != nil {
		low = override
	}
	return mean, low
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
