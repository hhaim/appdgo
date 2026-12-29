package pirtimeroff_test

import (
	"appdgo"
	"appdgo/apps/pirtimeroff"
	"appdgo/internal/testsupport"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const (
	acRequest = "input_boolean.ac1_input"
	acSwitch  = "switch.ac1"
)

func newOrderedPIRTimer(t *testing.T, initial string) *testsupport.SystemHarness {
	t.Helper()
	start := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	h := testsupport.NewSystemHarness(t, start, "UTC", map[string]string{
		acRequest: initial, acSwitch: initial, appdgo.HebcalEntity: "off",
	})
	ctx := t.Context()
	if err := h.Runtime.RegisterType(ctx, pirtimeroff.Type()); err != nil {
		t.Fatal(err)
	}
	input := appdgo.InstanceInput{
		ID: "motion", Type: "pir-timer-off", Name: "AC1 timer", Enabled: true, SchemaVersion: 1,
		Config: json.RawMessage(`{"entities":["input_boolean.ac1_input","switch.ac1"],"duration_minutes":15}`),
	}
	op, err := h.Runtime.SaveInstance(ctx, input, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, h.Runtime, op); result.Status != "completed" {
		t.Fatal(result)
	}
	testsupport.WaitAppReady(t, h.Runtime, input.ID)
	h.SuspendKeepalive()
	return h
}

func TestPIRTimerOffOrdersOutputs(t *testing.T) {
	h := newOrderedPIRTimer(t, "off")
	h.SetObservedState(acRequest, "on")
	status := pirStatus(t, h.Runtime)
	if status.Timer == nil {
		t.Fatal("helper ON did not start the shared timer", status)
	}
	deadline := status.Timer.Deadline
	h.Advance(time.Minute, true)
	h.SetObservedState(acSwitch, "on")
	h.SetObservedState(acSwitch, "off")
	h.SetObservedState(acSwitch, "on")
	if status := pirStatus(t, h.Runtime); status.Timer == nil || !status.Timer.Deadline.Equal(deadline) {
		t.Fatal("switch cycling moved the request's countdown", status)
	}

	h.HA.HoldServiceState.Store(true)
	h.Advance(14*time.Minute+200*time.Millisecond, true)
	h.RequireService("input_boolean", "turn_off", acRequest)
	h.Advance(time.Second, true)
	if status := pirStatus(t, h.Runtime); status.VerifyingEntity != acRequest || h.HA.ServiceCount.Load() != 1 {
		t.Fatal("advanced to the switch before observing helper OFF", status)
	}

	h.SetObservedState(acRequest, "off")
	h.RequireService("switch", "turn_off", acSwitch)
	if status := pirStatus(t, h.Runtime); status.VerifyingEntity != acSwitch || status.Timer != nil {
		t.Fatal("expected switch verification with no competing countdown", status)
	}
	h.SetObservedState(acSwitch, "off")
	waitPIRPhase(t, h.Runtime, "idle")
	h.Advance(25*time.Second, true)
	if status := pirStatus(t, h.Runtime); status.VerificationTimer != nil || h.HA.ServiceCount.Load() != 2 {
		t.Fatal("observed OFF did not finish the sequence", status)
	}
}

func TestPIRTimerOffSkipsAlreadyOffSwitch(t *testing.T) {
	h := newOrderedPIRTimer(t, "on")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.RequireService("input_boolean", "turn_off", acRequest)
	h.SetObservedState(acSwitch, "off")
	h.SetObservedState(acRequest, "off")
	waitPIRPhase(t, h.Runtime, "idle")
	if status := pirStatus(t, h.Runtime); status.VerificationTimer != nil || h.HA.ServiceCount.Load() != 1 {
		t.Fatal("requested OFF for a switch that was already off", status)
	}
}

func TestPIRTimerOffAcceptsAnActivationAfterAnotherOutputRecovers(t *testing.T) {
	h := newOrderedPIRTimer(t, "off")
	h.SetObservedState(acRequest, "unavailable")
	h.SetObservedState(acRequest, "on")
	if status := pirStatus(t, h.Runtime); status.Phase != "idle" || status.Timer != nil {
		t.Fatal("recovery started a countdown", status)
	}
	h.SetObservedState(acSwitch, "on")
	waitPIRPhase(t, h.Runtime, "countdown")
}

func TestPIRTimerOffPausesOrderedShutdownForHebcal(t *testing.T) {
	h := newOrderedPIRTimer(t, "on")
	h.HA.HoldServiceState.Store(true)
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.RequireService("input_boolean", "turn_off", acRequest)
	h.SetObservedState(appdgo.HebcalEntity, "on")
	h.SetObservedState(acRequest, "off")
	h.Advance(time.Minute, true)
	if status := pirStatus(t, h.Runtime); status.Phase != "paused" || status.Timer != nil || status.VerificationTimer != nil ||
		h.HA.ServiceCount.Load() != 1 {
		t.Fatal("ordered shutdown ran during Shabbat", status)
	}

	h.SetObservedState(appdgo.HebcalEntity, "off")
	waitPIRPhase(t, h.Runtime, "countdown")
	h.Advance(14*time.Minute, true)
	if h.HA.ServiceCount.Load() != 1 {
		t.Fatal("resumed sequence without a full countdown")
	}
	h.Advance(time.Minute+200*time.Millisecond, true)
	h.RequireService("switch", "turn_off", acSwitch)
	h.SetObservedState(acSwitch, "off")
	waitPIRPhase(t, h.Runtime, "idle")
}

func TestPIRTimerOffContinuesAfterAnOutputExhaustsRetries(t *testing.T) {
	for _, tc := range []struct {
		name              string
		requestOffEarlier bool
	}{
		{name: "Unresolved"},
		{name: "HelperTurnsOffDuringSwitchVerification", requestOffEarlier: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newOrderedPIRTimer(t, "on")
			h.HA.HoldServiceState.Store(true)
			h.Advance(15*time.Minute+21*time.Second, true)
			for range 4 {
				h.RequireService("input_boolean", "turn_off", acRequest)
			}
			h.RequireService("switch", "turn_off", acSwitch)
			if status := pirStatus(t, h.Runtime); !strings.Contains(status.LastError, acRequest) ||
				!strings.Contains(status.LastError, "3 retries") || status.VerifyingEntity != acSwitch ||
				h.HA.ServiceCount.Load() != 5 {
				t.Fatal("expected the helper failure and one switch request", status)
			}
			if tc.requestOffEarlier {
				h.SetObservedState(acRequest, "off")
				h.SetObservedState(acSwitch, "off")
			} else {
				h.SetObservedState(acSwitch, "off")
				waitPIRPhase(t, h.Runtime, "failed")
				h.SetObservedState(acRequest, "off")
			}
			waitPIRPhase(t, h.Runtime, "idle")
			if status := pirStatus(t, h.Runtime); status.LastError != "" {
				t.Fatal("all outputs off left a latched failure", status)
			}
		})
	}
}

func TestPIRTimerOffSingleInputBoolean(t *testing.T) {
	config := pirtimeroff.Config{Entity: acRequest, DurationMinutes: 15}
	h := newPIRTimerHarness(t, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC), config, "on", "off")
	h.Advance(15*time.Minute+200*time.Millisecond, true)
	h.RequireService("input_boolean", "turn_off", acRequest)
	h.WaitForState(acRequest, "off")
	waitPIRPhase(t, h.Runtime, "idle")
}
