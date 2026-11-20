package appdgo

import "testing"

func TestIsSaturdayReadsCachedEntityFlag(t *testing.T) {
	r, c := sdkFixture(t)
	r.trackedEntities[HebcalEntity] = true
	// Dates are descriptive; the integration's state is authoritative.
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"on","a":{"start":"2099-01-01T00:00:00","end":"2099-01-02T00:00:00"}}}}`), true); err != nil {
		t.Fatal(err)
	}
	if active, err := c.IsSaturday(); err != nil || !active {
		t.Fatal(active, err)
	}
	if !r.saturday {
		t.Fatal("initial hydration did not populate SDK flag")
	}
	if err := r.applyDelta([]byte(`{"c":{"hebcal.hebcal":{"+":{"s":"off"}}}}`), false); err != nil {
		t.Fatal(err)
	}
	if active, err := c.IsSaturday(); err != nil || active {
		t.Fatal(active, err)
	}
	if r.saturday {
		t.Fatal("entity update did not refresh SDK flag")
	}
	if len(r.pending) != 0 || len(r.timers) != 0 || len(r.eventListeners) != 0 {
		t.Fatal("query generated external work")
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"on"}}}`), true); err != nil {
		t.Fatal(err)
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"off"}}}`), true); err != nil {
		t.Fatal(err)
	}
	if r.saturday {
		t.Fatal("resynchronization retained the prior flag")
	}
}

func TestIsSaturdayRequiresUsableDeclaredCalendar(t *testing.T) {
	r, c := sdkFixture(t)
	r.trackedEntities[HebcalEntity] = true
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("missing calendar reported an ordinary day")
	}
	for _, value := range []string{"unknown", "unavailable", "unexpected"} {
		raw := `{"a":{"hebcal.hebcal":{"s":"` + value + `"}}}`
		if err := r.applyDelta([]byte(raw), true); err != nil {
			t.Fatal(err)
		}
		if _, err := c.IsSaturday(); err == nil {
			t.Fatal("unusable calendar reported an ordinary day", value)
		}
	}
	if err := r.applyDelta([]byte(`{"a":{"hebcal.hebcal":{"s":"off"}}}`), true); err != nil {
		t.Fatal(err)
	}
	r.apps[c.owner] = &appInstance{spec: AppSpec{}}
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("undeclared calendar read was accepted")
	}
	r.apps[c.owner].spec.ReadDependencies = []string{HebcalEntity}
	if _, err := c.IsSaturday(); err != nil {
		t.Fatal(err)
	}
	c.active = false
	if _, err := c.IsSaturday(); err == nil {
		t.Fatal("expired callback context was accepted")
	}
}
