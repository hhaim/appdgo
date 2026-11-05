// Package watermonitor supplies the metadata and typed configuration for the
// legacy CWaterMonitor. Bind Type to the Go automation factory when porting its
// behavior; this package does not replace or deploy the Python automation.
package watermonitor

import (
	"appdgo"
	_ "embed"
	"encoding/json"
)

//go:embed config.meta.yaml
var metadata []byte

type Config struct {
	SensorWaterTotal        string   `json:"sensor_water_total"`
	SensorWaterLeakDetector string   `json:"sensor_water_leak_detector"`
	SensorWaterBursts       string   `json:"sensor_water_bursts"`
	TapsSwitches            []string `json:"taps_switchs"`
	MaxDay                  int      `json:"max_day"`
	MaxBurstL0              int      `json:"max_burst_l0"`
	MaxBurstL1              int      `json:"max_burst_l1"`
	WatchdogDurationMin     int      `json:"watchdog_duration_min"`
	WatchdogLeakageTicks    int      `json:"watchdog_leakage_ticks"`
}

func Type(factory func(string, Config) (appdgo.AppSpec, error)) (appdgo.AppType, error) {
	return appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg Config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		return factory(id, cfg)
	})
}
