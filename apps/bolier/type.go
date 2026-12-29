package boilerautomation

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

//go:embed dashboard
var dashboardFiles embed.FS

type Config struct {
	Switch          string `json:"switch"`
	Temp            string `json:"temp"`
	InputAutomation string `json:"input_automation"`
	InputTempMin    string `json:"input_temp_min"`
	InputTempMax    string `json:"input_temp_max"`
	SensorEffPower  string `json:"sensor_eff_power"`
	SensorEffSolar  string `json:"sensor_eff_solar,omitempty"`
	InputSensor     string `json:"input_sensor,omitempty"`
	InputMin        int    `json:"input_min"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var config Config
		if err := appdgo.DecodeConfig(raw, &config); err != nil {
			return appdgo.AppSpec{}, err
		}
		return New(id, config)
	})
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(dashboardFiles, "dashboard")
	if err != nil {
		panic(err)
	}
	return typ
}

func validate(config Config) error {
	for _, field := range []struct {
		name, entity, domain string
	}{
		{"switch", config.Switch, "switch"},
		{"temp", config.Temp, "sensor"},
		{"input_automation", config.InputAutomation, "input_boolean"},
		{"input_temp_min", config.InputTempMin, "input_number"},
		{"input_temp_max", config.InputTempMax, "input_number"},
		{"sensor_eff_power", config.SensorEffPower, "variable"},
		{"input_sensor", config.InputSensor, "sensor"},
		{"sensor_eff_solar", config.SensorEffSolar, "variable"},
	} {
		if field.entity == "" && (field.name == "input_sensor" || field.name == "sensor_eff_solar") {
			continue
		}
		domain, object, ok := strings.Cut(field.entity, ".")
		if !ok || domain != field.domain || object == "" {
			return fmt.Errorf("%s must be a %s entity", field.name, field.domain)
		}
	}
	if config.InputMin < 1000 || config.InputMin > 4000 {
		return fmt.Errorf("input_min must be between 1000 and 4000 W")
	}
	return nil
}

func New(id string, config Config) (appdgo.AppSpec, error) {
	if err := validate(config); err != nil {
		return appdgo.AppSpec{}, err
	}
	a := &app{config: config, temp: defaultTemp}
	dependencies := []string{}
	for _, entity := range []string{
		config.Switch,
		config.Temp,
		config.InputAutomation,
		config.InputTempMin,
		config.InputTempMax,
		appdgo.HebcalEntity,
		"sun.sun",
	} {
		if entity != "" && !slices.Contains(dependencies, entity) {
			dependencies = append(dependencies, entity)
		}
	}
	optional := []string{config.Temp}
	if config.InputSensor != "" && !slices.Contains(dependencies, config.InputSensor) {
		dependencies = append(dependencies, config.InputSensor)
		optional = append(optional, config.InputSensor)
	}
	return appdgo.AppSpec{
		ID: id, Title: "Boiler", ReadDependencies: dependencies,
		AllowUnavailableReadDependencies: optional,
		ObserveUnavailable:               true,
		Initialize:                       a.initialize,
		HTTP:                             a.handleHTTP,
		PrepareConfig:                    a.prepareConfig,
		DashboardHistory: &appdgo.DashboardHistory{
			Version:  1,
			Source:   strings.Join([]string{config.Switch, config.Temp, config.InputTempMin, config.InputTempMax, config.InputSensor}, "\x00"),
			Snapshot: a.history.snapshot,
			Restore:  a.history.restore,
		},
		Recreate: func() (appdgo.AppSpec, error) { return New(id, config) },
	}, nil
}

func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	var next Config
	if err := appdgo.DecodeConfig(raw, &next); err != nil {
		return nil, err
	}
	if err := validate(next); err != nil {
		return nil, err
	}
	if next.Switch != a.config.Switch || next.Temp != a.config.Temp ||
		next.InputAutomation != a.config.InputAutomation ||
		next.InputTempMin != a.config.InputTempMin || next.InputTempMax != a.config.InputTempMax ||
		next.SensorEffPower != a.config.SensorEffPower || next.InputSensor != a.config.InputSensor ||
		next.SensorEffSolar != a.config.SensorEffSolar {
		return nil, fmt.Errorf("entity changes require restarting the app")
	}
	return func() { a.config = next }, nil
}
