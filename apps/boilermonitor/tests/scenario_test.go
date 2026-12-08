package boilermonitor_test

import (
	"appdgo"
	"appdgo/apps/boilermonitor"
	"appdgo/internal/testsupport"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	instance = "boiler-test"
	heater   = "switch.boiler"
	tank     = "sensor.boiler_temperature"
	meter    = "sensor.water_total"
	sun      = "sun.sun"
	cloud    = "sensor.boiler_test_cloud"
	prefix   = "sensor.boiler_monitor_test"
	zone     = "Asia/Jerusalem"
)

const monitorConfig = `{
	"switch":"switch.boiler","temperature":"sensor.boiler_temperature","water_meter":"sensor.water_total",
	"cloud_cover":"sensor.boiler_test_cloud","output_prefix":"sensor.boiler_monitor_test",
	"electric_low_threshold":8,"solar_low_threshold":4
}`

type monitorStatus struct {
	Phase         string    `json:"phase"`
	Restored      bool      `json:"restored"`
	Mode          string    `json:"mode"`
	LastRejection string    `json:"last_rejection"`
	NextEvening   time.Time `json:"next_evening"`
	Latest        []struct {
		Mode  string  `json:"mode"`
		Score float64 `json:"score"`
	} `json:"latest"`
}

type fixture struct {
	*testsupport.SystemHarness
	t        *testing.T
	sim      *testsupport.Simulator
	now      time.Time
	noon     time.Time
	db       string
	stop     func()
	daylight bool
}

func localTime(t *testing.T, day, hour, minute int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	return time.Date(2026, 12, day, hour, minute, 0, 0, loc)
}

func newFixture(t *testing.T, start time.Time, config string) *fixture {
	t.Helper()
	f := &fixture{t: t, sim: testsupport.NewSimulator(t), now: start, db: filepath.Join(t.TempDir(), "boiler.sqlite")}
	f.noon = time.Date(start.Year(), start.Month(), start.Day(), 12, 0, 0, 0, start.Location())
	f.postState(heater, "off", nil)
	f.postState(tank, "40", nil)
	f.postState(meter, "1000", nil)
	f.postState(cloud, "10", nil)
	f.setSun(false, false)
	f.boot()
	testsupport.WaitOperation(t, f.Runtime, f.save(config, true, 0))
	op, err := f.Runtime.SaveSettings(t.Context(), appdgo.SettingsInput{URL: f.sim.URL, AccessToken: &f.sim.Token, Timezone: zone})
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, f.Runtime, op); result.Status != "completed" {
		t.Fatalf("settings: %+v", result)
	}
	f.waitReady()
	return f
}

func (f *fixture) boot() {
	f.t.Helper()
	f.SystemHarness, f.stop = testsupport.StartSystemHarness(f.t, f.db, f.now, nil)
	if err := f.Runtime.RegisterType(f.t.Context(), boilermonitor.Type()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) waitReady() {
	f.t.Helper()
	testsupport.WaitAppReady(f.t, f.Runtime, instance)
	testsupport.WaitFor(f.t, func() bool { return f.status().Restored })
	f.SuspendKeepalive()
}

func (f *fixture) save(config string, create bool, revision int64) string {
	f.t.Helper()
	op, err := f.Runtime.SaveInstance(f.t.Context(), appdgo.InstanceInput{
		ID: instance, Name: "Test boiler monitor", Type: "boiler-monitor", Enabled: true,
		ExpectedRevision: revision, Config: json.RawMessage(config),
	}, create)
	if err != nil {
		f.t.Fatal(err)
	}
	return op
}

func (f *fixture) status() monitorStatus {
	f.t.Helper()
	return testsupport.ReadAppStatus[monitorStatus](f.t, f.Runtime, instance)
}

func (f *fixture) postState(entity, value string, attrs map[string]any) {
	f.t.Helper()
	payload, err := json.Marshal(appdgo.StateWrite{State: value, Attributes: attrs})
	if err != nil {
		f.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(f.t.Context(), http.MethodPost, f.sim.URL+"/sim/states/"+entity, bytes.NewReader(payload))
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("X-Hass-Sim", "1")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		f.t.Fatalf("simulator rejected %s with %s", entity, res.Status)
	}
}

func (f *fixture) observed(entity, value string, attrs map[string]any) {
	f.t.Helper()
	before, err := f.Clock.CachedState(f.t.Context(), entity)
	if err != nil {
		f.t.Fatal(err)
	}
	f.postState(entity, value, attrs)
	testsupport.WaitFor(f.t, func() bool {
		state, err := f.Clock.CachedState(f.t.Context(), entity)
		return err == nil && state.Revision > before.Revision && state.Value == value
	})
}

func (f *fixture) setSun(daylight, observed bool) {
	f.t.Helper()
	f.daylight = daylight
	value, elevation := "below_horizon", -20
	if daylight {
		value, elevation = "above_horizon", 35
	}
	attrs := map[string]any{"elevation": elevation, "next_noon": f.noon.Format(time.RFC3339)}
	if observed {
		f.observed(sun, value, attrs)
	} else {
		f.postState(sun, value, attrs)
	}
}

func (f *fixture) until(at time.Time) {
	f.t.Helper()
	f.Advance(at.Sub(f.now), true)
	f.now = at
}

func (f *fixture) heartbeat(temp string) {
	f.t.Helper()
	f.observed(tank, temp, nil)
	f.observed(meter, "1000", nil)
	f.setSun(f.daylight, true)
}

func (f *fixture) begin(mode string) time.Duration {
	f.t.Helper()
	length := 30 * time.Minute
	if mode == "electric" {
		f.setSun(false, true)
		f.heartbeat("40")
		f.observed(heater, "on", nil)
	} else {
		length = time.Hour
		start := f.noon.Add(-30 * time.Minute)
		f.until(start.Add(-time.Minute))
		f.setSun(true, true)
		f.heartbeat("40")
		f.observed(cloud, "10", nil)
		f.until(start)
	}
	status := f.status()
	if status.Phase != "measuring" || status.Mode != mode {
		f.t.Fatalf("expected %s measurement, got %+v", mode, status)
	}
	return length
}

func (f *fixture) measurementEnd(length time.Duration, temp string) time.Time {
	f.t.Helper()
	start := f.now
	for elapsed := 4 * time.Minute; elapsed < length; elapsed += 4 * time.Minute {
		f.until(start.Add(elapsed))
		f.heartbeat(temp)
	}
	// Keep the final readings distinct from the expiry callback.
	f.until(start.Add(length - 30*time.Second))
	f.heartbeat(temp)
	end := start.Add(length)
	f.until(end)
	if status := f.status(); status.Phase != "checking_meter" {
		f.t.Fatalf("expected meter grace period, got %+v", status)
	}
	f.until(end.Add(time.Minute))
	return end
}

func (f *fixture) accept(length time.Duration, temp string) {
	f.t.Helper()
	end := f.measurementEnd(length, temp)
	f.observed(meter, "1000", nil)
	f.until(end.Add(2 * time.Minute))
}

func (f *fixture) notices() []string {
	f.t.Helper()
	res, err := http.Get(f.sim.URL + "/sim/snapshot")
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	var body struct {
		Events []struct {
			Type string `json:"event_type"`
			Data struct {
				Domain      string            `json:"domain"`
				Service     string            `json:"service"`
				ServiceData map[string]string `json:"service_data"`
			} `json:"data"`
		} `json:"events"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		f.t.Fatal(err)
	}
	var notices []string
	for _, event := range body.Events {
		if event.Type == "call_service" && event.Data.Domain == "notify" && event.Data.Service == "notify" {
			notices = append(notices, event.Data.ServiceData["message"])
		}
	}
	return notices
}

func (f *fixture) metric(name string, value int) {
	f.t.Helper()
	if !f.hasMetric(name, value) {
		f.t.Fatalf("missing metric %s with value %d for %s", name, value, instance)
	}
}

func (f *fixture) hasMetric(name string, value int) bool {
	f.t.Helper()
	metrics, err := f.Runtime.Metrics(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	want := fmt.Sprintf("appdgo_app_dynamic_%s{app=%q,app_type=\"boiler-monitor\"} %d", name, instance, value)
	return strings.Contains(metrics, want+"\n")
}

func (f *fixture) waitForEveningNotice() {
	f.t.Helper()
	testsupport.WaitFor(f.t, func() bool {
		// The SQLite commit and HA acknowledgement finish asynchronously.
		// Advance virtual ticks so the runtime can dispatch both completions.
		f.until(f.now.Add(100 * time.Millisecond))
		return f.hasMetric("evening_notifications_total", 1)
	})
}

func (f *fixture) output(mode string, expected float64) {
	f.t.Helper()
	testsupport.WaitFor(f.t, func() bool {
		req, err := http.NewRequestWithContext(f.t.Context(), http.MethodGet, f.sim.URL+"/api/states/"+prefix+"_"+mode, nil)
		if err != nil {
			f.t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+f.sim.Token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			f.t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return false
		}
		var body struct {
			State      string         `json:"state"`
			Attributes map[string]any `json:"attributes"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			f.t.Fatal(err)
		}
		return body.State == fmt.Sprint(expected) && body.Attributes["unit_of_measurement"] == "°C/h" &&
			body.Attributes["measurement_at_seconds"] != nil
	})
}

func TestWaterUseAndTemperatureDrop(t *testing.T) {
	for _, mode := range []string{"electric", "solar"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, localTime(t, 7, 5, 0), monitorConfig)
			f.begin(mode)
			f.until(f.now.Add(time.Minute))
			f.observed(meter, "1003", nil)
			f.observed(tank, "35", nil)
			status := f.status()
			if status.LastRejection != mode+": water meter changed" || len(status.Latest) != 0 {
				t.Fatalf("expected one discarded window, got %+v", status)
			}
			f.until(localTime(t, 7, 20, 0))
			if alerts := f.notices(); len(alerts) != 0 {
				t.Fatalf("water use produced an alert: %v", alerts)
			}
			f.metric(mode+"_windows_discarded_total", 1)
			f.metric(mode+"_windows_accepted_total", 0)
		})
	}
}

func TestIndependentMeasurementVetoes(t *testing.T) {
	t.Run("temperature drop before the meter reports", func(t *testing.T) {
		f := newFixture(t, localTime(t, 7, 5, 0), monitorConfig)
		f.begin("solar")
		f.until(f.now.Add(4 * time.Minute))
		f.observed(tank, "39", nil)
		if reason := f.status().LastRejection; reason != "solar: tank temperature dropped abruptly" {
			t.Fatalf("unexpected rejection: %q", reason)
		}
		f.metric("solar_windows_discarded_total", 1)
	})
	t.Run("water usage during grace while temperature rises", func(t *testing.T) {
		f := newFixture(t, localTime(t, 7, 5, 0), monitorConfig)
		end := f.measurementEnd(f.begin("electric"), "43")
		f.observed(meter, "1002", nil)
		f.until(end.Add(2 * time.Minute))
		if status := f.status(); status.LastRejection != "electric: water meter changed" || len(status.Latest) != 0 {
			t.Fatalf("grace usage did not veto measurement: %+v", status)
		}
		f.metric("electric_windows_discarded_total", 1)
	})
	t.Run("stale cloud reading", func(t *testing.T) {
		f := newFixture(t, localTime(t, 7, 5, 0), monitorConfig)
		f.observed(cloud, "10", nil)
		f.until(f.noon.Add(-31 * time.Minute))
		f.setSun(true, true)
		f.heartbeat("40")
		f.until(f.noon.Add(-30 * time.Minute))
		if reason := f.status().LastRejection; reason != "solar: cloud cover exceeds 20% or is stale" {
			t.Fatalf("unexpected rejection: %q", reason)
		}
	})
}

func TestCombinedEveningNotificationWithLiveThresholdAndRestart(t *testing.T) {
	f := newFixture(t, localTime(t, 7, 5, 0), monitorConfig)
	f.accept(f.begin("electric"), "42")
	f.output("electric", 4)
	f.observed(heater, "off", nil)
	f.accept(f.begin("solar"), "39.5")
	f.output("solar", -0.5)
	f.metric("electric_windows_accepted_total", 1)
	f.metric("solar_windows_accepted_total", 1)

	f.until(localTime(t, 7, 19, 59))
	f.stop()
	f.boot()
	f.waitReady()
	if got := f.status(); len(got.Latest) != 2 || !got.NextEvening.Equal(localTime(t, 7, 20, 0)) {
		t.Fatalf("checkpoint or evening schedule lost after restart: %+v", got)
	}
	update := strings.Replace(monitorConfig, `"electric_low_threshold":8`, `"electric_low_threshold":5`, 1)
	op := f.save(update, false, 1)
	if result := testsupport.WaitOperation(t, f.Runtime, op); result.Status != "completed" {
		t.Fatalf("live threshold update: %+v", result)
	}
	if alerts := f.notices(); len(alerts) != 0 {
		t.Fatalf("sent before 20:00: %v", alerts)
	}
	f.until(localTime(t, 7, 20, 0))
	f.waitForEveningNotice()
	alerts := f.notices()
	if len(alerts) != 1 || !strings.Contains(alerts[0], "electric 4 below 5") ||
		!strings.Contains(alerts[0], "solar -0.5 below 4") {
		t.Fatalf("expected one combined alert with applied thresholds, got %v", alerts)
	}
	f.stop()
	f.boot()
	f.waitReady()
	f.until(localTime(t, 8, 20, 0))
	if alerts := f.notices(); len(alerts) != 1 {
		t.Fatalf("old readings generated another alert: %v", alerts)
	}
}

func TestMeasurementAcceptedAtCutoffReportsNextEvening(t *testing.T) {
	f := newFixture(t, localTime(t, 7, 19, 28), monitorConfig)
	f.accept(f.begin("electric"), "40")
	f.output("electric", 0)
	f.until(f.now.Add(time.Second))
	if notices := f.notices(); len(notices) != 0 {
		t.Fatalf("the cutoff's measurement appeared in the earlier interval: %v", notices)
	}
	f.until(localTime(t, 8, 20, 0))
	f.waitForEveningNotice()
	if notices := f.notices(); len(notices) != 1 || !strings.Contains(notices[0], "electric 0 below 8") {
		t.Fatalf("expected the flat measurement in the next evening's interval: %v", notices)
	}
}

func TestThresholdEqualityAndMonthlyBaseline(t *testing.T) {
	const novemberBaseline = `{"mode":"electric","month":11,"mean":10,"standard_deviation":1,"distinct_dates":20,"measurement_version":1}`
	for _, tc := range []struct {
		name, finalTemperature string
		alert                  bool
	}{
		{name: "equal to threshold", finalTemperature: "44"},
		{name: "below previous month's threshold", finalTemperature: "43", alert: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := strings.Replace(monitorConfig, `"electric_low_threshold":8`, `"baselines":[`+novemberBaseline+`]`, 1)
			start := localTime(t, 1, 0, 0).Add(-15 * time.Minute)
			f := newFixture(t, start, cfg)
			f.accept(f.begin("electric"), tc.finalTemperature)
			f.until(localTime(t, 1, 20, 0))
			if tc.alert {
				f.waitForEveningNotice()
				if notices := f.notices(); len(notices) != 1 || !strings.Contains(notices[0], "electric 6 below 8") {
					t.Fatalf("expected one notice using November's baseline, got %v", notices)
				}
			} else if notices := f.notices(); len(notices) != 0 {
				t.Fatalf("equal threshold qualified: %v", notices)
			}
		})
	}
}

func TestSuggestedYAML(t *testing.T) {
	body, err := os.ReadFile("../../../examples/apps/boiler-monitor.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Instances []struct {
			ID      string         `yaml:"id"`
			Type    string         `yaml:"type"`
			Name    string         `yaml:"name"`
			Version int            `yaml:"schema_version"`
			Enabled bool           `yaml:"enabled"`
			Config  map[string]any `yaml:"config"`
		} `yaml:"instances"`
	}
	if err := yaml.Unmarshal(body, &manifest); err != nil || len(manifest.Instances) != 1 {
		t.Fatalf("invalid example manifest: %+v, %v", manifest, err)
	}
	entry := manifest.Instances[0]
	if entry.Enabled || entry.Config["solar_low_threshold"] != nil {
		t.Fatal("example must start disabled with no provisional solar threshold")
	}
	cfg, err := json.Marshal(entry.Config)
	if err != nil {
		t.Fatal(err)
	}
	runtime, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "example.sqlite"))
	if err := runtime.RegisterType(t.Context(), boilermonitor.Type()); err != nil {
		t.Fatal(err)
	}
	op, err := runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: entry.ID, Name: entry.Name, Type: entry.Type, Enabled: entry.Enabled, SchemaVersion: entry.Version, Config: cfg,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if result := testsupport.WaitOperation(t, runtime, op); result.Status != "completed" {
		t.Fatalf("example did not import: %+v", result)
	}
}
