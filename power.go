package appdgo

import (
	"errors"
	"strings"
)

type Power uint8

const (
	PowerUnknown Power = iota
	PowerOff
	PowerOn
)

// PowerState interprets a usable HA state as on, off, or unknown. A climate
// entity is on when an enabled HVAC mode is selected, independent of hvac_action.
func PowerState(state StateSnapshot) Power {
	if !state.Usable {
		return PowerUnknown
	}
	if state.Value == "off" {
		return PowerOff
	}
	if strings.HasPrefix(state.EntityID, "climate.") {
		switch state.Value {
		case "heat", "cool", "heat_cool", "auto", "dry", "fan_only":
			return PowerOn
		}
	} else if state.Value == "on" {
		return PowerOn
	}
	return PowerUnknown
}

type PowerEdge uint8

const (
	PowerOnEdge PowerEdge = 1 << iota
	PowerOffEdge
	PowerBothEdges = PowerOnEdge | PowerOffEdge
)

// ListenPower observes explicit off/on edges. Unknown states and changes
// between enabled climate modes do not produce power edges.
func (c *AppContext) ListenPower(entity string, edge PowerEdge, callback StateCallback) (ListenerHandle, error) {
	if edge == 0 || edge&^PowerBothEdges != 0 {
		return "", errors.New("select at least one valid power edge")
	}
	return c.listenState(StateSpec{Entity: entity}, edge, callback)
}

func powerTransition(old, new StateSnapshot) PowerEdge {
	from, to := PowerState(old), PowerState(new)
	switch {
	case from == PowerOff && to == PowerOn:
		return PowerOnEdge
	case from == PowerOn && to == PowerOff:
		return PowerOffEdge
	default:
		return 0
	}
}
