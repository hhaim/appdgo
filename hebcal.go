package appdgo

import (
	"errors"
	"slices"
)

// HebcalEntity is the retained calendar entity supplied by the reference HA
// Hebcal integration. Apps using IsSaturday must declare this read dependency.
const HebcalEntity = "hebcal.hebcal"

// IsSaturday reads the SDK's cached Shabbat/holiday flag, not the civil weekday.
// The flag follows hebcal.hebcal's on/off state. It does not parse dates,
// register timers, publish events or control devices.
func (c *AppContext) IsSaturday() (bool, error) {
	if err := c.check(); err != nil {
		return false, err
	}
	if app := c.runtime.apps[c.owner]; app != nil && !slices.Contains(app.spec.ReadDependencies, HebcalEntity) {
		return false, errors.New("declare hebcal.hebcal in this app's ReadDependencies")
	}
	state, err := c.GetState(HebcalEntity)
	if err != nil {
		return false, err
	}
	if !state.Usable || (state.Value != "on" && state.Value != "off") {
		return false, ErrNotReady
	}
	return c.runtime.saturday, nil
}
