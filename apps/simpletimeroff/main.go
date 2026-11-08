// Package simpletimeroff ports the user's AppDaemon automation to the G1 API.
package simpletimeroff

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"strconv"
	"strings"
	"time"

	"appdgo"
	"appdgo/counters"
)

type Config struct {
	InputStart string   `json:"input_start"`
	InputTime  string   `json:"input_time"`
	Switches   []string `json:"switchs"`
}
type app struct {
	config                       Config
	timer                        appdgo.TimerHandle
	starts, cancels, expirations uint64
}

//go:embed ux/*
var assets embed.FS

// New returns a registration for Runtime.RegisterApp. The runtime owns the
// copied configuration and calls initialize only after the cache is ready.
func New(id string, config Config) appdgo.AppSpec {
	config.Switches = append([]string(nil), config.Switches...)
	a := &app{config: config}
	ux, _ := fs.Sub(assets, "ux")
	cdb := counters.NewCounterDb("automation")
	cdb.Add(counters.NewRec("starts_total", "Countdowns started.", "timers", &a.starts))
	cdb.Add(counters.NewRec("cancels_total", "Countdowns cancelled.", "timers", &a.cancels))
	cdb.Add(counters.NewRec("expirations_total", "Countdowns expired.", "timers", &a.expirations))
	cdbv := counters.NewCounterDbVec("simple_timer_off")
	cdbv.Add(cdb)
	return appdgo.AppSpec{Recreate: func() (appdgo.AppSpec, error) { return New(id, config), nil }, ID: id, Title: "Simple timer off", ReadDependencies: append([]string{config.InputStart, config.InputTime}, config.Switches...), Initialize: a.initialize, HTTP: a.handleHTTP, PrepareConfig: a.prepareConfig, UX: ux, Counters: cdbv}
}
func (a *app) initialize(ctx *appdgo.AppContext) error {
	ctx.Log("SimpleTimerOff")
	a.timer = ""
	if _, err := ctx.ListenState(appdgo.StateSpec{Entity: a.config.InputStart}, a.buttonChanged); err != nil {
		return err
	}
	// Fresh startup cannot recover the old deadline. If the input is already
	// on, start one new configured countdown instead of waiting for an edge.
	state, err := ctx.GetState(a.config.InputStart)
	if err != nil {
		return err
	}
	if state.Usable && state.Value == "on" {
		return a.startTimer(ctx)
	}
	return nil
}
func (a *app) timerDelay(ctx *appdgo.AppContext) (time.Duration, error) {
	s, err := ctx.GetState(a.config.InputTime)
	if err != nil {
		return 0, err
	}
	if !s.Usable {
		return 0, fmt.Errorf("timer input unavailable")
	}
	minutes, err := strconv.ParseFloat(strings.TrimSpace(s.Value), 64)
	if err != nil {
		return 0, err
	}
	const maxMinutes = int64((1<<63 - 1) / time.Minute)
	if math.IsNaN(minutes) || math.IsInf(minutes, 0) || minutes < 0 || math.Trunc(minutes) > float64(maxMinutes) {
		return 0, fmt.Errorf("invalid timer minutes")
	}
	return time.Duration(math.Trunc(minutes)) * time.Minute, nil
}
func (a *app) buttonChanged(ctx *appdgo.AppContext, event appdgo.StateChange) {
	if !event.New.Usable {
		return
	}
	if event.New.Value == "on" && a.timer == "" {
		if err := a.startTimer(ctx); err != nil {
			ctx.LogError("cannot start timer", err)
		}
	} else if event.New.Value == "off" && a.timer != "" {
		ctx.Log("stop timer")
		if err := a.cancelTimer(ctx); err != nil {
			ctx.LogError("cannot cancel timer", err)
		}
	}
}

func (a *app) startTimer(ctx *appdgo.AppContext) error {
	if a.timer != "" {
		return nil
	}
	delay, err := a.timerDelay(ctx)
	if err != nil {
		return err
	}
	ctx.Log("start timer for %d minutes for %v switches", delay/time.Minute, a.config.Switches)
	a.timer, err = ctx.RunIn(delay, a.timerFired)
	if err == nil {
		a.starts++
	}
	return err
}

func (a *app) cancelTimer(ctx *appdgo.AppContext) error {
	if a.timer == "" {
		return nil
	}
	_, err := ctx.CancelTimer(a.timer)
	if err == nil {
		a.cancels++
		a.timer = ""
	}
	return err
}
func (a *app) timerFired(ctx *appdgo.AppContext, event appdgo.TimerEvent) {
	if event.Handle != a.timer {
		return
	}
	a.expirations++
	a.timer = ""
	a.turnOff(ctx, a.config.InputStart)
	for _, entity := range a.config.Switches {
		ctx.Log("try to turn off %s", entity)
		state, err := ctx.GetState(entity)
		if err == nil && state.Usable && state.Value == "on" {
			ctx.Log("state was on, turn off %s", entity)
			a.turnOff(ctx, entity)
		}
	}
}
func (a *app) turnOff(ctx *appdgo.AppContext, entity string) {
	if _, err := ctx.TurnOff(entity, nil); err != nil {
		ctx.LogError("turn-off not admitted for "+entity, err)
	}
}

// prepareConfig decodes an independent candidate. The installer only assigns it.
func (a *app) prepareConfig(raw json.RawMessage) (func(), error) {
	var next Config
	if err := appdgo.DecodeConfig(raw, &next); err != nil {
		return nil, err
	}
	return func() { a.config = next }, nil
}
