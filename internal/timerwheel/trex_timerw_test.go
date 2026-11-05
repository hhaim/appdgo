// Copyright (c) 2020 Cisco Systems and/or its affiliates.
// Licensed under the Apache License, Version 2.0 (the "License");
// that can be found in the LICENSE file in the root of the source
// tree.
//
// Adapted from:
// https://github.com/cisco-system-traffic-generator/trex-emu/blob/master/src/emu/core/timerw_test.go

package timerwheel

import (
	"testing"
	"time"
)

type trexTest1Stats struct {
	ticks     uint32
	firstTick uint32
}

type trexEventTest struct {
	timer  Timer
	id     uint32
	dTick  uint32
	tTick  uint32
	timerw *CNATimerWheel
	stats  *trexTest1Stats
}

func (e *trexEventTest) onEvent() {
	if err := e.timerw.Start(&e.timer, 2*time.Second, Event{Callback: trexTimerCallback, A: e}); err != nil {
		panic(err)
	}
	e.stats.ticks++
	if e.stats.firstTick == 0 {
		e.stats.firstTick = e.timerw.ticks[0]
	}
}

func trexTimerCallback(a any, _ any) {
	a.(*trexEventTest).onEvent()
}

func TestTimerw1(t *testing.T) {
	timerw, err := NewTimerWEx(time.Second, 1024, 16, 4)
	if err != nil {
		t.Fatalf("can't init timerw: %v", err)
	}
	var i, numEvent, maxTicks uint32
	numEvent = 2
	maxTicks = 100

	events := make([]trexEventTest, numEvent)
	var globalStats trexTest1Stats

	for i = 0; i < numEvent; i++ {
		e := &events[i]
		e.id = i + 1
		e.dTick = 10 + i
		e.tTick = e.dTick
		e.timerw = timerw
		e.stats = &globalStats
		if err := timerw.Start(&e.timer, time.Duration(e.dTick)*time.Second, Event{Callback: trexTimerCallback, A: e}); err != nil {
			t.Fatal(err)
		}
	}

	for i = 0; i < maxTicks; i++ {
		timerw.OnTick()
	}

	expectedTicks := (maxTicks - 10) * numEvent / 2
	if globalStats.ticks != expectedTicks {
		t.Fatalf("expected ticks %d is not %d", expectedTicks, globalStats.ticks)
	}
}

func TestTimerw2(t *testing.T) {
	timerw, err := NewTimerWEx(time.Second, 1024, 16, 2)
	if err != nil {
		t.Fatalf("can't init timerw: %v", err)
	}
	var i, numEvent, maxTicks uint32
	numEvent = 1
	maxTicks = 2000

	events := make([]trexEventTest, numEvent)
	var globalStats trexTest1Stats

	for i = 0; i < numEvent; i++ {
		e := &events[i]
		e.id = i + 1
		e.dTick = 1200 + i
		e.tTick = e.dTick
		e.timerw = timerw
		e.stats = &globalStats
		if err := timerw.Start(&e.timer, time.Duration(e.dTick)*time.Second, Event{Callback: trexTimerCallback, A: e}); err != nil {
			t.Fatal(err)
		}
	}

	for i = 0; i < maxTicks; i++ {
		timerw.OnTick()
	}

	var expectedTicks uint32
	expectedTicks = 424
	if globalStats.firstTick != 1153 {
		t.Fatalf("first tick = %d, want 1153", globalStats.firstTick)
	}
	if globalStats.ticks != expectedTicks {
		t.Fatalf("expected ticks %d is not %d", expectedTicks, globalStats.ticks)
	}
}
