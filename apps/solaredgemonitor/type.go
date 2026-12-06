package solaredgemonitor

import (
	"appdgo"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

const sunEntity = "sun.sun"

type entities struct {
	Problem        string `json:"problem"`
	Status         string `json:"status"`
	VendorStatus   string `json:"vendor_status"`
	GridStatus     string `json:"grid_status"`
	Power          string `json:"ac_power"`
	Energy         string `json:"ac_energy"`
	VoltageL1      string `json:"voltage_l1"`
	VoltageL2      string `json:"voltage_l2"`
	VoltageL3      string `json:"voltage_l3"`
	Frequency      string `json:"frequency"`
	Temperature    string `json:"temperature"`
	Cloud          string `json:"cloud_coverage"`
	Precipitation  string `json:"precipitation_kind"`
	DailyEnergy    string `json:"daily_energy"`
	ForecastEnergy string `json:"forecast_energy"`
}

func (e entities) dependencies() []string {
	ids := []string{sunEntity}
	for _, id := range []string{e.Problem, e.Status, e.VendorStatus, e.GridStatus, e.Power, e.Energy,
		e.VoltageL1, e.VoltageL2, e.VoltageL3, e.Frequency, e.Temperature, e.Cloud, e.Precipitation, e.DailyEnergy, e.ForecastEnergy} {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

type limits struct {
	FaultMinutes     int      `json:"fault_escalation_minutes"`
	GridMinutes      int      `json:"grid_abnormal_minutes"`
	TelemetryMinutes int      `json:"telemetry_unavailable_minutes"`
	LowPower         float64  `json:"low_daytime_power_w"`
	LowMinutes       int      `json:"low_daytime_minutes"`
	MinElevation     float64  `json:"min_sun_elevation_deg"`
	MaxCloud         float64  `json:"max_cloud_coverage_pct"`
	DailyFloor       float64  `json:"daily_yield_floor_kwh"`
	SunsetMinutes    int      `json:"daily_check_after_sunset_minutes"`
	WeatherMaxAge    int      `json:"weather_max_age_minutes"`
	MinVoltage       *float64 `json:"min_voltage_v"`
	MaxVoltage       *float64 `json:"max_voltage_v"`
	MinFrequency     *float64 `json:"min_frequency_hz"`
	MaxFrequency     *float64 `json:"max_frequency_hz"`
	MaxTemperature   *float64 `json:"max_temperature_c"`
	MinForecast      float64  `json:"min_forecast_kwh"`
	MinShortfall     float64  `json:"min_forecast_shortfall_kwh"`
	MinShortfallPct  float64  `json:"min_forecast_shortfall_pct"`
}

type config struct {
	Entities      entities           `json:"entities"`
	Limits        limits             `json:"limits"`
	Notifications map[issueKind]bool `json:"notifications"`
}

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

func newApp(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return appdgo.AppSpec{}, err
	}
	for _, bounds := range []struct {
		name     string
		min, max *float64
	}{
		{"voltage", cfg.Limits.MinVoltage, cfg.Limits.MaxVoltage},
		{"frequency", cfg.Limits.MinFrequency, cfg.Limits.MaxFrequency},
	} {
		if bounds.min != nil && bounds.max != nil && *bounds.min >= *bounds.max {
			return appdgo.AppSpec{}, fmt.Errorf("%s minimum must be below maximum", bounds.name)
		}
	}
	deps := cfg.Entities.dependencies()
	a := &monitor{config: cfg, deps: deps}
	return appdgo.AppSpec{
		ID: id, Title: "SolarEdge Monitor", ReadDependencies: deps, AllowUnavailableInputs: true,
		Initialize: a.initialize, PrepareConfig: a.prepareConfig, HTTP: a.handleHTTP,
		DashboardHistory: &appdgo.DashboardHistory{
			Version: 1, Source: strings.Join(deps, ","), Snapshot: a.checkpoint, Restore: a.restore,
		},
	}, nil
}

func (a *monitor) prepareConfig(raw json.RawMessage) (func(), error) {
	var next config
	if err := appdgo.DecodeConfig(raw, &next); err != nil {
		return nil, err
	}
	return func() { a.config = next }, nil
}
