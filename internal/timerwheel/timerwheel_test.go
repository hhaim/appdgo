package timerwheel

import (
	"testing"
	"time"
)

type testTimerEvent struct {
	Table   string
	Key     string
	Version uint64
}

func TestWheelFiresTimerOnDueTick(t *testing.T) {
	wheel, err := New(time.Second, 8)
	if err != nil {
		t.Fatal(err)
	}
	var events []testTimerEvent
	var timer Timer
	err = wheel.Start(&timer, 3*time.Second, testEvent(&events, "dns", testTimerEvent{Key: "a", Version: 1}))
	if err != nil {
		t.Fatal(err)
	}

	tickWheel(wheel, 3)
	if len(events) != 0 {
		t.Fatalf("events before due = %d, want 0", len(events))
	}
	tickWheel(wheel, 1)
	if len(events) != 1 {
		t.Fatalf("events at due = %d, want 1", len(events))
	}
	if events[0].Key != "a" || events[0].Version != 1 {
		t.Fatalf("unexpected event: %+v", events[0])
	}
}

func TestWheelStopPreventsEvent(t *testing.T) {
	wheel, err := New(time.Second, 8)
	if err != nil {
		t.Fatal(err)
	}
	var events []testTimerEvent
	var timer Timer
	if err := wheel.Start(&timer, 3*time.Second, testEvent(&events, "dns", testTimerEvent{Key: "a", Version: 1})); err != nil {
		t.Fatal(err)
	}
	wheel.Stop(&timer)
	tickWheel(wheel, 5)
	if len(events) != 0 {
		t.Fatalf("events after stop = %d, want 0", len(events))
	}
}

func TestWheelHandlesMoreThanOneRotation(t *testing.T) {
	wheel, err := New(time.Second, 8)
	if err != nil {
		t.Fatal(err)
	}
	var events []testTimerEvent
	var timer Timer
	if err := wheel.Start(&timer, 10*time.Second, testEvent(&events, "dns", testTimerEvent{Key: "long", Version: 2})); err != nil {
		t.Fatal(err)
	}

	tickWheel(wheel, 8)
	if len(events) != 0 {
		t.Fatalf("events before long due = %d, want 0", len(events))
	}
	tickWheel(wheel, 1)
	if len(events) != 1 {
		t.Fatalf("events at long due = %d, want 1", len(events))
	}
	if events[0].Key != "long" || events[0].Version != 2 {
		t.Fatalf("unexpected long event: %+v", events[0])
	}
}

func TestWheelSchedulesHoursOnUpperLevel(t *testing.T) {
	wheel, err := New(time.Second, 1024)
	if err != nil {
		t.Fatal(err)
	}
	var events []testTimerEvent
	var timer Timer
	if err := wheel.Start(&timer, 2*time.Hour, testEvent(&events, "ipfix", testTimerEvent{Key: "flow", Version: 7})); err != nil {
		t.Fatal(err)
	}
	if timer.wheel == 0 {
		t.Fatalf("timer was scheduled on level 0, want an upper level")
	}

	tickWheel(wheel, 7168)
	if len(events) != 0 {
		t.Fatalf("events before upper-level bucket = %d, want 0", len(events))
	}
	tickWheel(wheel, 1)
	if len(events) != 1 {
		t.Fatalf("events at upper-level bucket = %d, want 1", len(events))
	}
	if events[0].Table != "ipfix" || events[0].Key != "flow" || events[0].Version != 7 {
		t.Fatalf("unexpected hour event: %+v", events[0])
	}
}

func testEvent(events *[]testTimerEvent, table string, payload testTimerEvent) Event {
	return Event{Callback: appendTestTimerEvent(events), A: table, B: payload}
}

func appendTestTimerEvent(events *[]testTimerEvent) TimerCallback {
	return func(a any, b any) {
		event := b.(testTimerEvent)
		event.Table = a.(string)
		*events = append(*events, event)
	}
}

func tickWheel(wheel *Wheel, count int) {
	for i := 0; i < count; i++ {
		wheel.OnTick()
	}
}
