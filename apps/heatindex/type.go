package heatindex

import (
	"appdgo"
	_ "embed"
	"encoding/json"
	"errors"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	Temp string `json:"temp"`
	Hum  string `json:"hum"`
	Out  string `json:"out"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		if cfg.Temp == cfg.Hum {
			return appdgo.AppSpec{}, errors.New("temperature and humidity must use different sensors")
		}
		a := &app{config: cfg}
		return appdgo.AppSpec{
			ID: id, Title: "Heat index",
			ReadDependencies:       []string{cfg.Temp, cfg.Hum, cfg.Out},
			AllowUnavailableInputs: true,
			Initialize:             a.initialize,
		}, nil
	})
	if err != nil {
		panic(err)
	}
	return typ
}
