// Package heatindex publishes the legacy AppDaemon heat index for one sensor pair.
package heatindex

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const fallbackSamples = "fallback_samples_total"

type app struct {
	config config
}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := c.AddCount(fallbackSamples, "Heat index calculations using a fallback temperature or humidity."); err != nil {
		return err
	}
	for _, entity := range []string{a.config.Temp, a.config.Hum} {
		if _, err := c.ListenState(appdgo.StateSpec{Entity: entity}, a.inputChanged); err != nil {
			return err
		}
	}
	c.Log("Heat index: initialized temperature=%s humidity=%s output=%s", a.config.Temp, a.config.Hum, a.config.Out)
	a.publish(c, false)
	return nil
}

func (a *app) inputChanged(c *appdgo.AppContext, _ appdgo.StateChange) {
	a.publish(c, true)
}

func (a *app) publish(c *appdgo.AppContext, live bool) {
	temp, tempValid := readNumber(c, a.config.Temp, 25.0)
	hum, humValid := readNumber(c, a.config.Hum, 50.0)
	if !tempValid || !humValid {
		if err := c.Inc(fallbackSamples, 1); err != nil {
			c.LogError("Heat index: count fallback sample", err)
		}
	}
	value := celsius(temp, hum)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		c.LogError("Heat index: calculate "+a.config.Out, fmt.Errorf("result is nonfinite for temperature=%g humidity=%g", temp, hum))
		return
	}
	// Retain the destination's attributes. A fallback or newly computed startup
	// value is unverified until a source sends a live update.
	output, _ := c.GetState(a.config.Out)
	state := strconv.FormatFloat(value, 'f', 1, 64)
	attrs := output.Attributes
	if attrs == nil {
		attrs = make(map[string]any)
	}
	sampledAt, _ := attrs["sampled_at"].(string)
	if !tempValid || !humValid || !output.Usable || output.Value != state {
		sampledAt = ""
	}
	if live && tempValid && humValid {
		now, err := c.Now()
		if err != nil {
			c.LogError("Heat index: read sample time", err)
			return
		}
		sampledAt = now.UTC().Format(time.RFC3339Nano)
	}
	attrs["sampled_at"] = sampledAt
	write := appdgo.StateWrite{State: state, Attributes: attrs}
	if _, err := c.SetState(a.config.Out, write, a.writeCompleted); err != nil {
		c.LogError("Heat index: submit write to "+a.config.Out, err)
	}
}

func (a *app) writeCompleted(c *appdgo.AppContext, result appdgo.OperationResult) {
	if result.Status != "acknowledged" {
		c.LogError("Heat index: write to "+a.config.Out, fmt.Errorf("operation %s: %s", result.Status, result.Error))
	}
}

func readNumber(c *appdgo.AppContext, entity string, fallback float64) (float64, bool) {
	state, _ := c.GetState(entity)
	value, err := strconv.ParseFloat(strings.TrimSpace(state.Value), 64)
	if !state.Usable || err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback, false
	}
	return value, true
}

// celsius ports ada.temp's two Fahrenheit formulas and its Celsius conversion.
func celsius(tempC, humidity float64) float64 {
	t := tempC*1.8 + 32.0
	h := humidity
	t2, h2 := t*t, h*h
	indexF := t
	switch {
	case t >= 80:
		indexF = -42.379 + 2.04901523*t + 10.14333127*h - 0.22475541*t*h -
			0.00683783*t2 - 0.05481717*h2 + 0.00122874*t2*h +
			0.00085282*t*h2 - 0.00000199*t2*h2
	case t > 69.9:
		indexF = 0.363445176 + 0.988622465*t + 4.777114035*h - 0.114037667*t*h -
			0.000850208*t2 - 0.020716198*h2 + 0.000687678*t2*h + 0.000274954*t*h2
	}
	return (indexF - 32.0) * 0.555556
}
