package solaredgemonitor

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

func vendorDetails(state appdgo.StateSnapshot) (string, string) {
	if !state.Usable {
		return "", ""
	}
	code, summary := "", ""
	for _, field := range []string{"status_text", "description"} {
		if text, ok := state.Attributes[field].(string); ok && strings.TrimSpace(text) != "" {
			summary = strings.TrimSpace(text)
			break
		}
	}
	for _, field := range []string{"status_value", "error_code"} {
		if value, ok := state.Attributes[field]; ok {
			code = fmt.Sprint(value)
			break
		}
	}
	if code == "" && state.EntityID != "" && state.Value != "on" {
		code = state.Value
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "", "0", "0x0", "00x0000":
		return "", ""
	}
	return bounded(summary, 160), bounded(code, 40)
}

func (a *monitor) currentVendor(c *appdgo.AppContext, started time.Time) (string, string) {
	problem := read(c, a.config.Entities.Problem)
	if problem.Value != "on" {
		return "", ""
	}
	summary, code := vendorDetails(problem)
	if summary != "" {
		return summary, code
	}
	vendor := read(c, a.config.Entities.VendorStatus)
	if vendor.Revision > 1 && !vendor.ReceivedAt.Before(started) {
		if text, value := vendorDetails(vendor); value != "" {
			return text, value
		}
	}
	return summary, code
}

func (a *monitor) faultSummary(c *appdgo.AppContext, now, started time.Time) string {
	if summary, _ := a.currentVendor(c, started); summary != "" {
		return "SolarEdge reports " + summary
	}
	e, limits := a.config.Entities, a.config.Limits
	if read(c, e.GridStatus).Value == "off" ||
		outside(c, now, e.VoltageL1, "V", limits.MinVoltage, limits.MaxVoltage) ||
		outside(c, now, e.VoltageL2, "V", limits.MinVoltage, limits.MaxVoltage) ||
		outside(c, now, e.VoltageL3, "V", limits.MinVoltage, limits.MaxVoltage) ||
		outside(c, now, e.Frequency, "Hz", limits.MinFrequency, limits.MaxFrequency) {
		return "SolarEdge fault with abnormal grid readings"
	}
	if outside(c, now, e.Temperature, "°C", nil, limits.MaxTemperature) {
		return "SolarEdge fault with elevated inverter temperature"
	}
	return "SolarEdge inverter fault, cause unavailable"
}

func outside(c *appdgo.AppContext, now time.Time, id, unit string, low, high *float64) bool {
	state := read(c, id)
	value, ok := measurement(state, unit)
	return ok && state.Revision > 1 && recent(now, state.ReceivedAt, diagnosticMaxAge) &&
		((low != nil && value < *low) || (high != nil && value > *high))
}

func (a *monitor) gridReadings(c *appdgo.AppContext) string {
	e := a.config.Entities
	var readings []string
	for _, item := range []struct{ label, id, unit string }{
		{"L1", e.VoltageL1, "V"}, {"L2", e.VoltageL2, "V"}, {"L3", e.VoltageL3, "V"}, {"Frequency", e.Frequency, "Hz"},
	} {
		if value, ok := measurement(read(c, item.id), item.unit); ok {
			readings = append(readings, fmt.Sprintf("%s %.1f %s", item.label, value, item.unit))
		}
	}
	return strings.Join(readings, ", ")
}

func (a *monitor) faultReadings(c *appdgo.AppContext, now time.Time) string {
	e := a.config.Entities
	var details []string
	if state := read(c, e.Status).Value; state != "" {
		details = append(details, "Inverter state "+bounded(state, 80))
	}
	if grid := read(c, e.GridStatus).Value; grid != "" {
		details = append(details, "Grid status "+bounded(grid, 20))
	}
	if grid := a.gridReadings(c); grid != "" {
		details = append(details, grid)
	}
	if temperature, ok := measurement(read(c, e.Temperature), "°C"); ok {
		details = append(details, fmt.Sprintf("Inverter temperature %.1f °C", temperature))
	}
	if power, ok := measurement(read(c, e.Power), "W"); ok {
		details = append(details, fmt.Sprintf("AC output %.0f W", power))
	}
	if active := a.history.Active[inverterFault]; active != nil {
		if _, code := a.currentVendor(c, active.StartedAt); code != "" {
			details = append(details, "Vendor code "+code)
		}
		now = active.StartedAt
	}
	if previous, ok := measurement(a.lastProducing, "W"); ok && previous >= a.config.Limits.LowPower &&
		recent(now, a.lastProducing.ReceivedAt, 5*time.Minute) {
		details = append(details, fmt.Sprintf("Producing sample %.0f W received at %s", previous, a.lastProducing.ReceivedAt.In(now.Location()).Format("15:04:05")))
	}
	return strings.Join(details, ". ")
}

func bounded(value string, limit int) string {
	chars := []rune(value)
	return string(chars[:min(len(chars), limit)])
}
