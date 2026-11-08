package appdgo_test

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"appdgo"
	"appdgo/ada"
)

// Test apps below deliberately use only public SDK APIs. The test-only clock
// bridge controls G1 time; commands still cross a real local WebSocket.
type systemHarness struct {
	t     *testing.T
	r     *appdgo.Runtime
	clock *appdgo.SystemTestClock
	ha    *fakeHA
}

func newSystemHarness(t *testing.T, start time.Time, zone string, specs ...appdgo.AppSpec) *systemHarness {
	t.Helper()
	r, clock, err := appdgo.NewSystemTestRuntime(filepath.Join(t.TempDir(), "system.sqlite"), start)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go r.Run(ctx)
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.Done():
		case <-time.After(5 * time.Second):
			t.Error("runtime shutdown stuck")
		}
	})
	h := &systemHarness{t, r, clock, newHA(t, map[string]string{"switch.test": "off"})}
	for _, spec := range specs {
		if err := registerFixtureApp(r, ctx, spec); err != nil {
			t.Fatal(err)
		}
	}
	token := testToken
	id, err := r.SaveSettings(ctx, appdgo.SettingsInput{URL: h.ha.server.URL, AccessToken: &token, Timezone: zone})
	if err != nil {
		t.Fatal(err)
	}
	if op := waitOp(t, r, id); op.Status != "completed" {
		t.Fatal(op)
	}
	waitFor(t, func() bool { return snap(t, r).Status.Ready })
	for _, spec := range specs {
		waitAppReady(t, r, spec.ID)
	}
	return h
}

func (h *systemHarness) advance(d time.Duration, settle bool) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var after func()
	if settle {
		after = func() {
			waitFor(h.t, func() bool {
				_, pending, err := h.clock.Resources(ctx)
				if err != nil {
					h.t.Fatal(err)
				}
				return pending == 0
			})
		}
	}
	if err := h.clock.Advance(ctx, d, after); err != nil {
		h.t.Fatal(err)
	}
}

func (h *systemHarness) suspendKeepalive() {
	h.t.Helper()
	if err := h.clock.SuspendKeepalive(context.Background()); err != nil {
		h.t.Fatal(err)
	}
}

type firing struct{ App, At string }

func recordFiring(t *testing.T, trace *[]firing, app string, c *appdgo.AppContext) {
	t.Helper()
	now, err := c.Now()
	if err != nil {
		t.Error(err)
		return
	}
	*trace = append(*trace, firing{app, now.Format(time.RFC3339)})
}

func dailyApp(t *testing.T, trace *[]firing, id, clock string, days []time.Weekday) appdgo.AppSpec {
	return appdgo.AppSpec{ID: id, Initialize: func(c *appdgo.AppContext) error {
		_, err := c.RunDaily(clock, days, func(c *appdgo.AppContext, _ appdgo.TimerEvent) { recordFiring(t, trace, id, c) })
		return err
	}}
}

// Exercise three independent automation objects together, both DST transitions,
// leap day, year wrap and exact local-date/weekday counts. Expected times are
// constructed independently, without calling the engine's calendar functions.
func TestSystemSimulatedWeekAndYear(t *testing.T) {
	for _, days := range []int{7, 365, 366} {
		t.Run(fmt.Sprintf("%ddays", days), func(t *testing.T) {
			zone, _ := time.LoadLocation("Asia/Jerusalem")
			year := 2028
			if days == 365 {
				year = 2027
			}
			start := time.Date(year, 1, 1, 0, 0, 0, 0, zone)
			var trace []firing
			specs := []appdgo.AppSpec{
				dailyApp(t, &trace, "morning", "07:00", nil),
				dailyApp(t, &trace, "workdays", "18:15", []time.Weekday{time.Sunday, time.Monday, time.Tuesday, time.Wednesday, time.Thursday}),
				dailyApp(t, &trace, "weekend", "09:30", []time.Weekday{time.Friday, time.Saturday}),
			}
			h := newSystemHarness(t, start, zone.String(), specs...)
			h.suspendKeepalive()
			begin := time.Now()
			end := start.AddDate(0, 0, days)
			h.advance(end.Sub(start), true)
			var want []firing
			for date := start; date.Before(end); date = date.AddDate(0, 0, 1) {
				want = append(want, firing{"morning", time.Date(date.Year(), date.Month(), date.Day(), 7, 0, 0, 0, zone).Format(time.RFC3339)})
				if date.Weekday() == time.Friday || date.Weekday() == time.Saturday {
					want = append(want, firing{"weekend", time.Date(date.Year(), date.Month(), date.Day(), 9, 30, 0, 0, zone).Format(time.RFC3339)})
				} else {
					want = append(want, firing{"workdays", time.Date(date.Year(), date.Month(), date.Day(), 18, 15, 0, 0, zone).Format(time.RFC3339)})
				}
			}
			if !reflect.DeepEqual(trace, want) {
				t.Fatalf("firing trace mismatch: got %d callbacks, want %d\ngot %v\nwant %v", len(trace), len(want), trace, want)
			}
			if timers, _, err := h.clock.Resources(context.Background()); err != nil || timers != 3 {
				t.Fatalf("timer leak: got %d, want 3", timers)
			}
			t.Logf("simulated %d civil days; checked %d exact callbacks in %s", days, len(trace), time.Since(begin))
		})
	}
}

func TestSystemDSTGapAndFold(t *testing.T) {
	for _, tc := range []struct {
		name, zone, start, clock string
		duration                 time.Duration
		want                     []string
	}{
		{"JerusalemGap", "Asia/Jerusalem", "2028-03-23T00:00:00+02:00", "02:30", 72 * time.Hour, []string{"2028-03-23T02:30:00+02:00", "2028-03-25T02:30:00+03:00"}},
		{"JerusalemFold", "Asia/Jerusalem", "2028-10-28T00:00:00+03:00", "01:30", 72 * time.Hour, []string{"2028-10-28T01:30:00+03:00", "2028-10-29T01:30:00+03:00", "2028-10-30T01:30:00+02:00"}},
		{"NewYorkGap", "America/New_York", "2028-03-11T00:00:00-05:00", "02:30", 72 * time.Hour, []string{"2028-03-11T02:30:00-05:00", "2028-03-13T02:30:00-04:00"}},
		{"NewYorkFold", "America/New_York", "2028-11-04T00:00:00-04:00", "01:30", 72 * time.Hour, []string{"2028-11-04T01:30:00-04:00", "2028-11-05T01:30:00-04:00", "2028-11-06T01:30:00-05:00"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, err := time.Parse(time.RFC3339, tc.start)
			if err != nil {
				t.Fatal(err)
			}
			var trace []firing
			h := newSystemHarness(t, start, tc.zone, dailyApp(t, &trace, "dst", tc.clock, nil))
			h.suspendKeepalive()
			h.advance(tc.duration, true)
			var got []string
			for _, f := range trace {
				got = append(got, f.At)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v; want %v", got, tc.want)
			}
		})
	}
}

func TestSystemDelayAcrossDST(t *testing.T) {
	for _, tc := range []struct{ name, start, want string }{
		{"forward", "2028-03-24T01:55:00+02:00", "2028-03-24T03:05:00+03:00"},
		{"backward", "2028-10-29T01:55:00+03:00", "2028-10-29T01:05:00+02:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, _ := time.Parse(time.RFC3339, tc.start)
			var trace []firing
			spec := appdgo.AppSpec{ID: "delay", Initialize: func(c *appdgo.AppContext) error {
				_, err := c.RunIn(10*time.Minute, func(c *appdgo.AppContext, _ appdgo.TimerEvent) { recordFiring(t, &trace, "delay", c) })
				return err
			}}
			h := newSystemHarness(t, start, "Asia/Jerusalem", spec)
			h.suspendKeepalive()
			h.advance(10*time.Minute-time.Nanosecond, true)
			if len(trace) != 0 {
				t.Fatal("delay fired early", trace)
			}
			h.advance(time.Nanosecond+200*time.Millisecond, true)
			if len(trace) != 1 || trace[0].At != tc.want {
				t.Fatalf("got %v; want %s", trace, tc.want)
			}
			h.advance(time.Hour, true)
			if len(trace) != 1 {
				t.Fatal("one-shot repeated", trace)
			}
		})
	}
}

// A weekday controller starts a delay that issues a real service command. This
// combines calendar, delay, WebSocket ack, state hydration and completion paths.
func TestSystemWeekWithDeviceCommands(t *testing.T) {
	start := time.Date(2028, 1, 2, 0, 0, 0, 0, time.UTC)
	var fired, completed int
	spec := appdgo.AppSpec{ID: "lights", ReadDependencies: []string{"switch.test"}, Initialize: func(c *appdgo.AppContext) error {
		_, err := c.RunDaily("19:00", []time.Weekday{time.Monday, time.Wednesday, time.Friday}, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			_, err := c.TurnOn("switch.test", func(c *appdgo.AppContext, result appdgo.OperationResult) {
				if result.Status != "acknowledged" {
					t.Errorf("on: %s", result.Status)
				}
			})
			if err != nil {
				t.Error(err)
			}
			_, err = c.RunIn(10*time.Minute, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
				fired++
				_, err := c.TurnOff("switch.test", func(c *appdgo.AppContext, result appdgo.OperationResult) {
					if result.Status != "acknowledged" {
						t.Errorf("off: %s", result.Status)
					}
					completed++
				})
				if err != nil {
					t.Error(err)
				}
			})
			if err != nil {
				t.Error(err)
			}
		})
		return err
	}}
	h := newSystemHarness(t, start, "UTC", spec)
	h.suspendKeepalive()
	h.advance(7*24*time.Hour, true)
	// Acknowledgements enqueue completion callbacks for the next owner tick.
	h.advance(time.Second, true)
	if fired != 3 || completed != 3 || h.ha.serviceCount.Load() != 6 {
		t.Fatalf("fired=%d completed=%d commands=%d", fired, completed, h.ha.serviceCount.Load())
	}
	var commands []string
	for i := 0; i < 6; i++ {
		select {
		case call := <-h.ha.serviceCalls:
			commands = append(commands, call.Service)
		default:
			t.Fatal("missing command")
		}
	}
	if !reflect.DeepEqual(commands, []string{"turn_on", "turn_off", "turn_on", "turn_off", "turn_on", "turn_off"}) {
		t.Fatal(commands)
	}
}

// The shared weekly-window controller is also exercised through SDK callbacks.
func TestSystemWeeklyWindow(t *testing.T) {
	start := time.Date(2028, 1, 2, 0, 0, 0, 0, time.UTC) // Sunday
	var trace []firing
	spec := appdgo.AppSpec{ID: "window", Initialize: func(c *appdgo.AppContext) error {
		_, err := c.RegisterSchedule(ada.ScheduleConfig{DisableStartup: true, Rules: []ada.Rule{{Start: ada.Point{Day: 2, Time: "22:00"}, End: ada.Point{Day: 3, Time: "06:00"}, Mode: "night"}}}, func(c *appdgo.AppContext, e appdgo.ScheduleEvent) { recordFiring(t, &trace, e.State, c) })
		return err
	}}
	h := newSystemHarness(t, start, "UTC", spec)
	h.suspendKeepalive()
	h.advance(14*24*time.Hour, true)
	want := []firing{{"on", "2028-01-03T22:00:00Z"}, {"off", "2028-01-04T06:00:00Z"}, {"on", "2028-01-10T22:00:00Z"}, {"off", "2028-01-11T06:00:00Z"}}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("got %v; want %v", trace, want)
	}
}

func TestSystemDelayResetCancelAndStop(t *testing.T) {
	start := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	var trace []firing
	spec := appdgo.AppSpec{ID: "delays", Initialize: func(c *appdgo.AppContext) error {
		cancelled, err := c.RunIn(time.Minute, func(*appdgo.AppContext, appdgo.TimerEvent) { t.Error("cancelled timer fired") })
		if err != nil {
			return err
		}
		if _, err = c.CancelTimer(cancelled); err != nil {
			return err
		}
		reset, err := c.RunIn(time.Minute, func(c *appdgo.AppContext, _ appdgo.TimerEvent) { recordFiring(t, &trace, "reset", c) })
		if err != nil {
			return err
		}
		if err = c.ResetTimer(reset, 48*time.Hour); err != nil {
			return err
		}
		_, err = c.RunIn(72*time.Hour, func(*appdgo.AppContext, appdgo.TimerEvent) { t.Error("stopped app fired") })
		return err
	}}
	h := newSystemHarness(t, start, "UTC", spec)
	h.suspendKeepalive()
	h.advance(48*time.Hour-time.Nanosecond, true)
	if len(trace) != 0 {
		t.Fatal("reset fired at original/early deadline", trace)
	}
	h.advance(time.Nanosecond+200*time.Millisecond, true)
	if !reflect.DeepEqual(trace, []firing{{"reset", "2028-01-03T00:00:00Z"}}) {
		t.Fatal(trace)
	}
	if err := h.r.StopApp(context.Background(), "delays"); err != nil {
		t.Fatal(err)
	}
	h.advance(365*24*time.Hour, true)
	if timers, _, err := h.clock.Resources(context.Background()); err != nil || timers != 0 {
		t.Fatalf("stopped owner retained timers: %d, %v", timers, err)
	}
}

func delayedCommandApp(t *testing.T, results *[]string) appdgo.AppSpec {
	return appdgo.AppSpec{ID: "command", ReadDependencies: []string{"switch.test"}, Initialize: func(c *appdgo.AppContext) error {
		_, err := c.RunIn(5*time.Second, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			_, err := c.TurnOff("switch.test", func(_ *appdgo.AppContext, op appdgo.OperationResult) { *results = append(*results, op.Status) })
			if err != nil {
				t.Error(err)
			}
		})
		return err
	}}
}

func (h *systemHarness) onlyCommand() appdgo.Operation {
	h.t.Helper()
	for _, op := range snap(h.t, h.r).Operations {
		if op.Kind == "turn_off" {
			return op
		}
	}
	h.t.Fatal("command operation missing")
	return appdgo.Operation{}
}

func TestSystemWebSocketCommandFailures(t *testing.T) {
	for _, fault := range []string{"rejected", "disconnectAfterSend", "missingAckThenLateAck"} {
		t.Run(fault, func(t *testing.T) {
			var results []string
			h := newSystemHarness(t, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), "UTC", delayedCommandApp(t, &results))
			switch fault {
			case "rejected":
				h.ha.rejectService.Store(true)
			case "disconnectAfterSend":
				h.ha.dropAction.Store(true)
			default:
				h.ha.silentService.Store(true)
			}
			h.advance(5200*time.Millisecond, false)
			waitFor(t, func() bool { return h.ha.serviceCount.Load() == 1 })
			want := "unknown"
			if fault == "rejected" {
				want = "failed"
			}
			if fault == "missingAckThenLateAck" {
				h.advance(10200*time.Millisecond, false)
			} else if fault == "disconnectAfterSend" {
				waitFor(t, func() bool { return snap(t, h.r).Status.Phase == "reconnecting" })
				h.advance(2*time.Second, false)
				waitFor(t, func() bool { return snap(t, h.r).Status.Ready })
			}
			waitFor(t, func() bool { return h.onlyCommand().FinishedAt != nil })
			op := h.onlyCommand()
			if op.Status != want {
				t.Fatalf("got %+v; want %s", op, want)
			}
			if fault == "missingAckThenLateAck" {
				h.ha.mu.Lock()
				for client := range h.ha.clients {
					client.send(map[string]any{"id": h.ha.lastServiceID.Load(), "type": "result", "success": true})
				}
				h.ha.mu.Unlock()
			}
			if fault == "disconnectAfterSend" {
				// Fresh Initialize deliberately registers a new delayed action.
				// Stop that new execution before advancing; the interrupted
				// operation itself must never be replayed or completed twice.
				if err := h.r.StopApp(context.Background(), "command"); err != nil {
					t.Fatal(err)
				}
			}
			h.advance(time.Minute, true)
			if h.ha.serviceCount.Load() != 1 {
				t.Fatal("command replayed after failure")
			}
			if op = h.onlyCommand(); op.Status != want {
				t.Fatalf("late ack changed terminal outcome: %+v", op)
			}
			expected := []string{want}
			if fault == "disconnectAfterSend" {
				expected = nil
			} // Old owner was discarded.
			if !reflect.DeepEqual(results, expected) {
				t.Fatalf("completion count/status: %v", results)
			}
		})
	}
}

func TestSystemWebSocketHeartbeatTimeout(t *testing.T) {
	var trace []firing
	h := newSystemHarness(t, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), "UTC", dailyApp(t, &trace, "daily", "07:00", nil))
	h.ha.dropPong.Store(true)
	h.advance(30200*time.Millisecond, false)
	waitFor(t, func() bool {
		_, pending, err := h.clock.Resources(context.Background())
		return err == nil && pending > 0
	})
	h.advance(10200*time.Millisecond, false)
	waitFor(t, func() bool { return snap(t, h.r).Status.Phase == "reconnecting" })
	h.ha.dropPong.Store(false)
	h.advance(2*time.Second, false)
	waitFor(t, func() bool { return snap(t, h.r).Status.Ready })
	h.suspendKeepalive()
	h.advance(24*time.Hour, true)
	if !reflect.DeepEqual(trace, []firing{{"daily", "2028-01-01T07:00:00Z"}}) {
		t.Fatalf("schedule lost or duplicated after reconnect: %v", trace)
	}
}

func TestSystemWebSocketInvalidEntityStream(t *testing.T) {
	spec := appdgo.AppSpec{ID: "reader", ReadDependencies: []string{"switch.test"}, Initialize: func(*appdgo.AppContext) error { return nil }}
	h := newSystemHarness(t, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), "UTC", spec)
	auths := h.ha.authCount.Load()
	h.ha.mu.Lock()
	for client := range h.ha.clients {
		client.send(map[string]any{"id": client.subscription, "type": "event", "event": map[string]any{"a": "invalid entities"}})
	}
	h.ha.mu.Unlock()
	waitFor(t, func() bool { return snap(t, h.r).Status.Phase == "reconnecting" })
	if snap(t, h.r).Status.Ready {
		t.Fatal("invalid stream kept runtime ready")
	}
	h.advance(2*time.Second, false)
	waitFor(t, func() bool { return h.ha.authCount.Load() > auths && snap(t, h.r).Status.Ready })
	waitAppReady(t, h.r, "reader")
	if h.ha.serviceCount.Load() != 0 {
		t.Fatal("recovery sent a device command")
	}
}

func TestSystemAbsoluteAndSimultaneousTimers(t *testing.T) {
	start := time.Date(2028, 12, 31, 23, 59, 0, 0, time.UTC)
	var relative, absolute int
	spec := appdgo.AppSpec{ID: "batch", Initialize: func(c *appdgo.AppContext) error {
		// More than the dispatch budget (64); queued work must make progress.
		for i := 0; i < 130; i++ {
			if _, err := c.RunIn(time.Minute, func(*appdgo.AppContext, appdgo.TimerEvent) { relative++ }); err != nil {
				return err
			}
		}
		_, err := c.RunAtTime(start.Add(time.Minute), func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			absolute++
			now, err := c.Now()
			if err != nil || now.Before(start.Add(time.Minute)) {
				t.Error("absolute timer fired early", now, err)
			}
		})
		return err
	}}
	h := newSystemHarness(t, start, "UTC", spec)
	h.suspendKeepalive()
	h.advance(time.Minute-time.Nanosecond, true)
	if relative != 0 || absolute != 0 {
		t.Fatal("timers fired early")
	}
	h.advance(time.Second, true)
	if relative != 130 || absolute != 1 {
		t.Fatalf("lost/duplicated queued callbacks: relative=%d absolute=%d", relative, absolute)
	}
	if timers, _, err := h.clock.Resources(context.Background()); err != nil || timers != 0 {
		t.Fatalf("one-shots retained: %d %v", timers, err)
	}
}
