package pirtimeroff_test

import (
	"appdgo/apps/pirtimeroff"
	"testing"
)

func TestConfigRejectsNonMotionEntity(t *testing.T) {
	_, err := pirtimeroff.New("motion", pirtimeroff.Config{
		Entity: "light.room", DurationMinutes: 15, PIREntities: []string{"switch.motion"},
	})
	if err == nil {
		t.Fatal("accepted a switch as a PIR input")
	}
}
