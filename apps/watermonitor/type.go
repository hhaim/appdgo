package watermonitor

import (
	"appdgo"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var dashboardAssets embed.FS

const sunEntity = "sun.sun"

type config struct {
	Meter            string   `json:"sensor_water_total"`
	LeakOutput       string   `json:"sensor_water_leak_detector"`
	BurstOutput      string   `json:"sensor_water_bursts"`
	Presence         string   `json:"presence_entity"`
	Taps             []string `json:"taps_switchs"`
	XiaomiGatewayMAC string   `json:"xiaomi_gateway_mac,omitempty"`
	DailyLimit       int64    `json:"max_day"`
	BurstLimit       int64    `json:"max_burst_l0"`
	IrrigationLimit  int64    `json:"max_burst_l1"`
	AwayLimit        int64    `json:"max_away_burst_liters"`
	DurationMinutes  int      `json:"watchdog_duration_min"`
	LeakageBursts    int      `json:"watchdog_leakage_ticks"`
	QuietSeconds     int      `json:"flow_quiet_seconds"`
	TapGraceSeconds  int      `json:"tap_grace_seconds"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		cfg, err := decode(raw)
		if err != nil {
			return appdgo.AppSpec{}, err
		}
		a := &app{config: cfg, reading: -1}
		dependencies := append([]string{cfg.Meter, cfg.Presence, sunEntity}, cfg.Taps...)
		return appdgo.AppSpec{
			ID: id, Title: "Water monitor", ReadDependencies: dependencies,
			ObserveUnavailable: true, Initialize: a.initialize, PrepareConfig: a.prepareConfig, HTTP: a.handleHTTP,
			DashboardHistory: &appdgo.DashboardHistory{
				Version: 1, Source: cfg.Meter, Snapshot: a.history.snapshot, Restore: a.history.restore,
			},
		}, nil
	})
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(dashboardAssets, "dashboard")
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
	if cfg.LeakOutput == cfg.BurstOutput {
		return config{}, fmt.Errorf("burst and leak outputs must be different variables")
	}
	cfg.XiaomiGatewayMAC = strings.TrimSpace(cfg.XiaomiGatewayMAC)
	if cfg.XiaomiGatewayMAC != "" {
		mac, err := net.ParseMAC(cfg.XiaomiGatewayMAC)
		if err != nil || len(mac) != 6 {
			return config{}, fmt.Errorf("xiaomi_gateway_mac must be a six-byte MAC address")
		}
		cfg.XiaomiGatewayMAC = mac.String()
	}
	if cfg.DailyLimit < 1 || cfg.BurstLimit < 1 || cfg.AwayLimit < 1 || cfg.LeakageBursts < 0 {
		return config{}, fmt.Errorf("water limits must be positive and leakage tolerance must be nonnegative")
	}
	if cfg.IrrigationLimit < cfg.BurstLimit {
		return config{}, fmt.Errorf("irrigation burst limit must be at least the normal burst limit")
	}
	// The shared UI allows each instance to customize its slider ranges.
	// Validate timing before converting a saved value to time.Duration.
	const daySeconds = 24 * 60 * 60
	if cfg.QuietSeconds < 30 || cfg.QuietSeconds > daySeconds {
		return config{}, fmt.Errorf("quiet interval must be between 30 seconds and one day")
	}
	if cfg.DurationMinutes < 1 || cfg.DurationMinutes > daySeconds/60 || cfg.TapGraceSeconds < 0 || cfg.TapGraceSeconds > daySeconds {
		return config{}, fmt.Errorf("sustained-flow duration and tap grace must be within one day, with a positive duration")
	}
	seen := make(map[string]bool, len(cfg.Taps))
	for _, tap := range cfg.Taps {
		if seen[tap] {
			return config{}, fmt.Errorf("duplicate tap switch %q", tap)
		}
		seen[tap] = true
	}
	return cfg, nil
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	cfg, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return func() { a.config = cfg }, nil
}
