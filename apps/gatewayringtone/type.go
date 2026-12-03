package gatewayringtone

import (
	"appdgo"
	"appdgo/ada"
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"strings"
)

//go:embed config.meta.yaml
var metadata []byte

type config struct {
	Mode           string `json:"mode"`
	GatewayMAC     string `json:"xiaomi_gateway_mac"`
	ManualTrigger  string `json:"manual_trigger,omitempty"`
	ManualRingtone string `json:"manual_ringtone,omitempty"`
	WakeTime       string `json:"wake_time,omitempty"`
	WakeDays       []int  `json:"wake_days,omitempty"`
	WakeRingtoneID int    `json:"wake_ringtone_id,omitempty"`
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, newSpec)
	if err != nil {
		panic(err)
	}
	return typ
}

func newSpec(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return appdgo.AppSpec{}, err
	}
	mac, err := net.ParseMAC(strings.TrimSpace(cfg.GatewayMAC))
	if err != nil || len(mac) != 6 {
		return appdgo.AppSpec{}, errors.New("xiaomi_gateway_mac must be a six-byte MAC address")
	}
	cfg.GatewayMAC = mac.String()
	a := &app{config: cfg}
	spec := appdgo.AppSpec{ID: id, Title: "Xiaomi gateway ringtone"}
	switch cfg.Mode {
	case "manual":
		spec.ReadDependencies = []string{cfg.ManualTrigger, cfg.ManualRingtone}
		spec.AllowUnavailableInputs = true
		spec.Initialize = a.initializeManual
	case "wakeup":
		if _, err := ada.ParseClock(cfg.WakeTime); err != nil {
			return appdgo.AppSpec{}, errors.New("wake_time must be HH:MM or HH:MM:SS")
		}
		if len(cfg.WakeDays) == 0 || cfg.WakeRingtoneID < 0 {
			return appdgo.AppSpec{}, errors.New("wakeup requires at least one weekday and a nonnegative ringtone ID")
		}
		for _, value := range cfg.WakeDays {
			day, err := ada.DayOfWeek(value)
			if err != nil {
				return appdgo.AppSpec{}, err
			}
			a.wakeDays = append(a.wakeDays, day)
		}
		spec.Initialize = a.initializeWakeup
	default:
		return appdgo.AppSpec{}, errors.New("mode must be manual or wakeup")
	}
	return spec, nil
}
