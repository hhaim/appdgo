package basebuttonlistener

import (
	"appdgo"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	Button             string `json:"button_entity"`
	Control            string `json:"control_entity"`
	Lights             string `json:"lights_entity"`
	AC                 string `json:"ac_entity"`
	TV                 string `json:"tv_entity"`
	TVMAC              string `json:"tv_mac"`
	TVBroadcastAddress string `json:"tv_broadcast_address"`
	HDMISource         string `json:"hdmi_source"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		mac, err := net.ParseMAC(cfg.TVMAC)
		if err != nil || len(mac) != 6 {
			return appdgo.AppSpec{}, errors.New("tv_mac must be a six-byte MAC address")
		}
		address, err := netip.ParseAddr(cfg.TVBroadcastAddress)
		if err != nil || !address.Is4() {
			return appdgo.AppSpec{}, errors.New("tv_broadcast_address must be an IPv4 address")
		}
		if cfg.Control == cfg.AC {
			return appdgo.AppSpec{}, errors.New("control_entity and ac_entity must be different helpers")
		}
		return newSpec(id, cfg), nil
	})
	if err != nil {
		panic(err)
	}
	return typ
}

func newSpec(id string, cfg config) appdgo.AppSpec {
	a := &app{config: cfg}
	return appdgo.AppSpec{
		ID: id, Title: "Basement button",
		ReadDependencies:       []string{cfg.Button, cfg.Control, cfg.TV},
		AllowUnavailableInputs: true,
		Initialize:             a.initialize,
		Recreate: func() (appdgo.AppSpec, error) {
			return newSpec(id, cfg), nil
		},
	}
}
