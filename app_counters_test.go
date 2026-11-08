package appdgo

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"appdgo/counters"
)

func counterContext(t *testing.T) (*AppContext, *appInstance) {
	t.Helper()
	r := &Runtime{execution: newExecution(1)}
	a := r.newAppInstance(AppSpec{ID: "first"}, 1)
	a.initialized = true
	r.apps["first"] = a
	return &AppContext{r, "first", 1, true, r.epoch}, a
}

func TestDynamicCounterValidationAndBounds(t *testing.T) {
	c, a := counterContext(t)
	for _, name := range []string{"", "reads", "Reads_total", "reads-total", "reads__total", "_reads_total", "reads total", strings.Repeat("a", 59) + "_total"} {
		if err := c.AddCount(name, "Reads."); err == nil {
			t.Errorf("invalid counter name accepted: %q", name)
		}
	}
	for _, help := range []string{"", " \n", strings.Repeat("a", 513)} {
		if err := c.AddCount("reads_total", help); err == nil {
			t.Errorf("invalid description accepted: %q", help)
		}
	}
	if a.dynamicCounters != nil {
		t.Fatal("invalid registration mutated the CDBV")
	}
	if err := c.Inc("reads_total", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown counter: %v", err)
	}
	if err := c.AddCount("reads_total", "Reads."); err != nil {
		t.Fatal(err)
	}
	for _, delta := range []int64{0, 2, 3} {
		if err := c.Inc("reads_total", delta); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Inc("reads_total", -1); err == nil {
		t.Fatal("negative increment accepted")
	}
	if err := c.AddCount("reads_total", "Reads."); err != nil {
		t.Fatal(err)
	}
	if err := c.AddCount("reads_total", "Changed."); err == nil {
		t.Fatal("conflicting definition accepted")
	}
	if len(a.dynamicCounters.Vec) != 1 || a.counts["reads_total"].Value() != uint64(5) {
		t.Fatal("registration reset or duplicated the counter")
	}
	value := a.counts["reads_total"].Counter.(*uint64)
	*value = math.MaxUint64
	if err := c.Inc("reads_total", 1); err == nil || *value != math.MaxUint64 {
		t.Fatal("overflow wrapped the counter")
	}
	for i := 1; i < 256; i++ {
		if err := c.AddCount(fmt.Sprintf("counter_%d_total", i), "Count."); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AddCount("overflow_total", "Count."); !errors.Is(err, ErrBusy) {
		t.Fatalf("capacity exceeded: %v", err)
	}
	if err := c.AddCount("reads_total", "Reads."); err != nil {
		t.Fatalf("idempotent registration at capacity: %v", err)
	}
}

func TestDynamicCountersRequireActiveOwnedCallback(t *testing.T) {
	c, a := counterContext(t)
	if err := c.AddCount("reads_total", "Reads."); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]*AppContext{
		"nil":              nil,
		"expired":          {c.runtime, c.owner, c.generation, false, c.runtime.epoch},
		"stale generation": {c.runtime, c.owner, 2, true, c.runtime.epoch},
		"system":           {c.runtime, "system", 0, true, c.runtime.epoch},
	} {
		t.Run(name, func(t *testing.T) {
			if err := invalid.AddCount("other_total", "Other."); err == nil {
				t.Fatal("invalid context defined a counter")
			}
			if err := invalid.Inc("reads_total", 1); err == nil {
				t.Fatal("invalid context incremented a counter")
			}
		})
	}
	other := c.runtime.newAppInstance(AppSpec{ID: "second"}, 2)
	other.initialized = true
	c.runtime.apps["second"] = other
	otherContext := &AppContext{c.runtime, "second", 2, true, c.runtime.epoch}
	if err := otherContext.Inc("reads_total", 1); !errors.Is(err, ErrNotFound) {
		t.Fatal("another app's counter was accessible")
	}
	if a.counts["reads_total"].Value() != uint64(0) {
		t.Fatal("rejected operations changed the counter")
	}
}

func TestDynamicCountersShareCustomCounterBudgetAndReserveDatabase(t *testing.T) {
	for _, name := range []string{"runtime", "dynamic"} {
		vec := counters.NewCounterDbVec("custom")
		vec.Add(counters.NewCounterDb(name))
		if err := validateCounters(vec); err == nil {
			t.Errorf("reserved CDB accepted: %s", name)
		}
	}
	c, a := counterContext(t)
	db := counters.NewCounterDb("custom")
	for i := 0; i < 255; i++ {
		db.Add(counters.NewRec(fmt.Sprintf("count_%d_total", i), "Count.", "events", new(uint64)))
	}
	a.counters.Add(db)
	if err := c.AddCount("last_total", "Count."); err != nil {
		t.Fatal(err)
	}
	if err := c.AddCount("overflow_total", "Count."); !errors.Is(err, ErrBusy) {
		t.Fatalf("static and dynamic counts did not share a limit: %v", err)
	}
}
