package simpletimeroff

import (
	"appdgo"
	_ "embed"
	"encoding/json"
)

//go:embed config.meta.yaml
var metadata []byte

func Type() appdgo.AppType {
	t, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg Config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		return New(id, cfg), nil
	})
	if err != nil {
		panic(err)
	}
	return t
}
