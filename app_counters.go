package appdgo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"

	"appdgo/counters"
)

type appStats struct{ Reads, StateCallbacks, EventCallbacks, TimerCallbacks, ServiceCalls, Notifications, Completions, StateWrites, PublishedEvents uint64 }

func (r *Runtime) newAppInstance(spec AppSpec, generation uint64) *appInstance {
	a := &appInstance{spec: spec, generation: generation}
	a.counters = counters.NewCounterDbVec("appdgo_app")
	db := counters.NewCounterDb("runtime")
	for _, entry := range []struct {
		name, help string
		value      *uint64
	}{
		{"cache_reads_total", "Cached state reads.", &a.stats.Reads},
		{"state_callbacks_total", "State transition callbacks.", &a.stats.StateCallbacks},
		{"event_callbacks_total", "HA event callbacks.", &a.stats.EventCallbacks},
		{"timer_callbacks_total", "Timer callbacks.", &a.stats.TimerCallbacks},
		{"service_calls_total", "Admitted HA service commands.", &a.stats.ServiceCalls},
		{"notifications_total", "Admitted PageFire notifications.", &a.stats.Notifications},
		{"completions_total", "Operation completion callbacks.", &a.stats.Completions},
		{"state_writes_total", "Admitted HA representation state writes.", &a.stats.StateWrites},
		{"published_events_total", "Admitted HA event publications.", &a.stats.PublishedEvents},
	} {
		db.Add(counters.NewRec(entry.name, entry.help, "events", entry.value))
	}
	a.counters.Add(db)
	if spec.Counters != nil {
		a.counters.AddVec(spec.Counters)
	}
	return a
}

// AddCount defines an app-owned counter in the dynamic CDB. Call it during
// Initialize (or another active callback) before Inc. Names must end in _total.
// Repeating an identical definition preserves its value across HA reconnects.
// Counters are in memory and start at zero when the app object is replaced.
func (c *AppContext) AddCount(name, help string) error {
	if err := c.check(); err != nil {
		return err
	}
	a := c.runtime.apps[c.owner]
	if a == nil {
		return errors.New("counters require an application callback")
	}
	if !appID.MatchString(name) || strings.Contains(name, "-") || strings.Contains(name, "__") || !strings.HasSuffix(name, "_total") {
		return errors.New("counter name must start with a lowercase letter, contain up to 64 lowercase letters, digits or single underscores, and end in _total")
	}
	if strings.TrimSpace(help) == "" || len(help) > 512 {
		return errors.New("counter description must contain 1 to 512 bytes")
	}
	if rec := a.counts[name]; rec != nil {
		if rec.Help != help {
			return errors.New("counter is already defined with a different description")
		}
		return nil
	}
	count := 0
	for _, db := range a.counters.Vec {
		if db.Name != "runtime" {
			count += len(db.Vec)
		}
	}
	if count >= 256 {
		return ErrBusy
	}
	if a.dynamicCounters == nil {
		a.dynamicCounters = counters.NewCounterDb("dynamic")
		a.counts = make(map[string]*counters.CounterRec)
		a.counters.Add(a.dynamicCounters)
	}
	rec := counters.NewRec(name, help, "events", new(uint64))
	a.dynamicCounters.Add(rec)
	a.counts[name] = rec
	return nil
}

// Inc adds a nonnegative delta to a counter defined by AddCount in this app.
// Like all AppContext calls it must run inside an active G1 callback.
func (c *AppContext) Inc(name string, delta int64) error {
	if err := c.check(); err != nil {
		return err
	}
	a := c.runtime.apps[c.owner]
	if a == nil {
		return errors.New("counters require an application callback")
	}
	rec := a.counts[name]
	if rec == nil {
		return ErrNotFound
	}
	if delta < 0 {
		return errors.New("counter increment must be nonnegative")
	}
	value := rec.Counter.(*uint64)
	if uint64(delta) > math.MaxUint64-*value {
		return errors.New("counter increment would overflow")
	}
	*value += uint64(delta)
	return nil
}

func (c *AppContext) count(field string) {
	a := c.runtime.apps[c.owner]
	if a == nil {
		return
	}
	switch field {
	case "read":
		a.stats.Reads++
	case "state":
		a.stats.StateCallbacks++
	case "event":
		a.stats.EventCallbacks++
	case "timer":
		a.stats.TimerCallbacks++
	case "service":
		a.stats.ServiceCalls++
	case "notify":
		a.stats.Notifications++
	case "completion":
		a.stats.Completions++
	case "write":
		a.stats.StateWrites++
	case "publish":
		a.stats.PublishedEvents++
	}
}

func (r *Runtime) Counters(ctx context.Context, id string, meta, zero bool) (json.RawMessage, error) {
	v, err := r.call(ctx, func() (any, error) {
		values := map[string]any{}
		matched := false
		ids := []string{}
		for app := range r.apps {
			if id == "" || id == app {
				ids = append(ids, app)
			}
		}
		sort.Strings(ids)
		for _, app := range ids {
			a := r.apps[app]
			matched = true
			r.invoke(app, a.generation, func(*AppContext) {
				snapshot := map[string]any{"values": a.counters.MarshalValues(zero)}
				if meta {
					snapshot["meta"] = a.counters.MarshalMeta()
				}
				values[app] = snapshot
			})
		}
		if id != "" && !matched {
			return nil, ErrNotFound
		}
		return json.Marshal(values)
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

func (r *Runtime) Metrics(ctx context.Context) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		var b strings.Builder
		fmt.Fprintf(&b, "# HELP appdgo_automation_restarts_total Automation execution restarts after HA session loss.\n# TYPE appdgo_automation_restarts_total counter\nappdgo_automation_restarts_total %d\n", r.status.AutomationRestarts)
		fmt.Fprintf(&b, "# HELP appdgo_commands_rejected_total Commands rejected by bounded admission.\n# TYPE appdgo_commands_rejected_total counter\nappdgo_commands_rejected_total %d\n", r.status.CommandsRejected)
		fmt.Fprintf(&b, "# TYPE appdgo_commands_outstanding gauge\nappdgo_commands_outstanding %d\n# TYPE appdgo_command_payload_bytes gauge\nappdgo_command_payload_bytes %d\n", len(r.commandLeases), r.commandBytes())
		seen := map[string]bool{}
		ids := []string{}
		for id := range r.apps {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			a := r.apps[id]
			appType := "compiled"
			if config, ok := r.instances[id]; ok {
				appType = config.Type
			}
			r.invoke(id, a.generation, func(*AppContext) {
				output := a.counters.PrometheusLabels(true, map[string]string{"app": id, "app_type": appType})
				for _, line := range strings.Split(output, "\n") {
					if line == "" {
						continue
					}
					if strings.HasPrefix(line, "#") {
						parts := strings.Fields(line)
						if len(parts) < 3 {
							continue
						}
						key := parts[1] + " " + parts[2]
						if seen[key] {
							continue
						}
						seen[key] = true
					}
					b.WriteString(line)
					b.WriteByte('\n')
				}
			})
		}
		return b.String(), nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func validateCounters(vec *counters.CounterDbVec) error {
	if vec == nil {
		return nil
	}
	if len(vec.Vec) > 16 {
		return ErrBusy
	}
	seen := map[string]bool{"runtime": true, "dynamic": true}
	count := 0
	for _, db := range vec.Vec {
		if db == nil || !appID.MatchString(db.Name) || strings.Contains(db.Name, "-") || seen[db.Name] {
			return errors.New("counter databases require unique names; runtime and dynamic are reserved")
		}
		seen[db.Name] = true
		records := map[string]bool{}
		for _, rec := range db.Vec {
			count++
			if rec == nil || !appID.MatchString(rec.Name) || strings.Contains(rec.Name, "-") || records[rec.Name] {
				return errors.New("counter records require unique valid names")
			}
			records[rec.Name] = true
			value := reflect.ValueOf(rec.Counter)
			if !value.IsValid() || value.Kind() != reflect.Pointer || value.IsNil() {
				return errors.New("counter must point to a non-nil numeric value")
			}
			if _, ok := rec.FloatValue(); !ok {
				return errors.New("counter value must point to a supported numeric type")
			}
		}
	}
	if count > 256 {
		return ErrBusy
	}
	return nil
}
