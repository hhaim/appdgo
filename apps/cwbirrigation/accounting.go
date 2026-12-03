package cwbirrigation

import (
	"appdgo"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type totalWrite struct {
	handle appdgo.OperationHandle
	value  float64
}

func (a *app) waterBaseline(c *appdgo.AppContext, i int) *float64 {
	cfg := a.config.Taps[i]
	if cfg.WaterTotal == "" {
		return nil
	}
	for peer, peerCfg := range a.config.Taps {
		if peer != i && switchState(c, peerCfg.Switch) != "off" {
			c.Log("irrigation tap=%s water attribution unavailable: peer switch=%s is active or unconfirmed OFF", cfg.Name, peerCfg.Switch)
			return nil
		}
	}
	value, err := readNumber(c, a.config.WaterMeter)
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" water baseline", err)
		return nil
	}
	return &value
}

func (a *app) recordRun(c *appdgo.AppContext, i int) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	if !tap.openedAt.IsZero() {
		now, err := c.Now()
		if err != nil {
			c.LogError("irrigation tap="+cfg.Name+" runtime accounting", err)
		} else {
			a.history[i].recordRun(tap, now)
			if cfg.TimeTotal != "" {
				a.addTotal(c, cfg.TimeTotal, now.Sub(tap.openedAt).Minutes())
			}
		}
	}
	if tap.waterStart == nil {
		return
	}
	value, err := readNumber(c, a.config.WaterMeter)
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" water accounting", err)
		return
	}
	if value < *tap.waterStart {
		c.LogError("irrigation tap="+cfg.Name+" water accounting", fmt.Errorf("meter decreased from %g to %g", *tap.waterStart, value))
		return
	}
	a.addTotal(c, cfg.WaterTotal, value-*tap.waterStart)
}

func (a *app) addTotal(c *appdgo.AppContext, entity string, delta float64) {
	if delta <= 0 {
		return
	}
	value, err := readNumber(c, entity)
	if err != nil {
		c.LogError("irrigation total "+entity, err)
		return
	}
	// A second run can end before HA publishes the first write's state update.
	if pending, ok := a.totalWrites[entity]; ok {
		value = math.Max(value, pending.value)
	}
	next := math.Round((value+delta)*10) / 10
	if math.IsNaN(next) || math.IsInf(next, 0) {
		c.LogError("irrigation total "+entity, fmt.Errorf("total overflow: %g + %g", value, delta))
		return
	}
	if next <= value {
		return
	}
	handle, err := c.CallService(appdgo.ServiceCall{
		Domain: "variable", Service: "set_variable",
		Data: map[string]any{"variable": strings.TrimPrefix(entity, "variable."), "value": strconv.FormatFloat(next, 'f', 1, 64)},
	}, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			if a.totalWrites[entity].handle == appdgo.OperationHandle(result.ID) {
				delete(a.totalWrites, entity)
			}
			logOperationError(c, "irrigation total "+entity, result)
		}
	})
	if err != nil {
		c.LogError("irrigation total "+entity, err)
		return
	}
	if a.totalWrites == nil {
		a.totalWrites = make(map[string]totalWrite)
	}
	a.totalWrites[entity] = totalWrite{handle: handle, value: next}
}

func (a *app) totalChanged(_ *appdgo.AppContext, event appdgo.StateChange) {
	pending, ok := a.totalWrites[event.EntityID]
	if ok && event.New.Usable {
		if value, err := strconv.ParseFloat(event.New.Value, 64); err == nil && value == pending.value {
			delete(a.totalWrites, event.EntityID)
		}
	}
}

func (a *app) resetQueue(c *appdgo.AppContext, i int) {
	cfg, tap := a.config.Taps[i], &a.taps[i]
	queue, err := readNumber(c, cfg.Queue)
	if err != nil {
		c.LogError("irrigation tap="+cfg.Name+" queue reset skipped", err)
		return
	}
	if queue != tap.queueAtStart {
		c.Log("irrigation tap=%s queue reset skipped: queue changed from %.2f to %.2f during run", cfg.Name, tap.queueAtStart, queue)
		return
	}
	c.Log("irrigation tap=%s requesting reset of weather queue=%s", cfg.Name, cfg.Queue)
	label := "irrigation tap=" + cfg.Name + " queue reset"
	if _, err := c.CallService(appdgo.ServiceCall{
		Domain: "wb_irrigation", Service: "set_value",
		Data: map[string]any{"entity_id": cfg.Queue, "value": 0.0},
	}, logCompletion(label)); err != nil {
		c.LogError(label, err)
	}
}

func notify(c *appdgo.AppContext, message string) {
	if _, err := c.Notify(message, logCompletion("irrigation notification")); err != nil {
		c.LogError("irrigation notification", err)
	}
}

func logCompletion(label string) appdgo.Completion {
	return func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" && result.Status != "acknowledged" {
			logOperationError(c, label, result)
		}
	}
}

func logOperationError(c *appdgo.AppContext, label string, result appdgo.OperationResult) {
	c.LogError(label, fmt.Errorf("operation %s status=%s error=%s", result.ID, result.Status, result.Error))
}
