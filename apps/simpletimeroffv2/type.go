package simpletimeroffv2

import (
	"appdgo"
	_ "embed"
	"encoding/json"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	Switch    string `json:"switch"`
	InputTime string `json:"input_time"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		a := &app{config: cfg}
		return appdgo.AppSpec{
			ID: id, Title: "Simple timer off v2",
			ReadDependencies:   []string{cfg.Switch, cfg.InputTime},
			ObserveUnavailable: true,
			Initialize:         a.initialize,
		}, nil
	})
	if err != nil {
		panic(err)
	}
	return typ
}
