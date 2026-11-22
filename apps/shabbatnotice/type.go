package shabbatnotice

import (
	"appdgo"
	_ "embed"
	"encoding/json"
)

//go:embed config.meta.yaml
var metadata []byte

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, _ json.RawMessage) (appdgo.AppSpec, error) {
		return New(id), nil
	})
	if err != nil {
		panic(err)
	}
	return typ
}

func New(id string) appdgo.AppSpec {
	a := &app{}
	return appdgo.AppSpec{
		ID: id, Title: "Shabbat notices",
		ReadDependencies: []string{appdgo.HebcalEntity},
		Initialize:       a.initialize,
		Recreate: func() (appdgo.AppSpec, error) {
			return New(id), nil
		},
	}
}
