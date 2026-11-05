package ada

import (
	"encoding/json"
	"testing"
	"time"
)

func instant(t *testing.T, text, zone string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", text, loc)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestWeeklyMatchingBoundariesAndWeekWrap(t *testing.T) {
	for _, tc := range []struct {
		name string
		rule Rule
		at   string
		want bool
	}{
		{"hour arithmetic before", Rule{Start: Point{"11:00", 1}, End: Point{"12:00", 1}}, "2026-11-08 10:59", false},
		{"Sunday start inclusive", Rule{Start: Point{"11:00", 1}, End: Point{"12:00", 1}}, "2026-11-08 11:00", true},
		{"Sunday end exclusive", Rule{Start: Point{"11:00", 1}, End: Point{"12:00", 1}}, "2026-11-08 12:00", false},
		{"Saturday to Monday Sunday", Rule{Start: Point{"22:00", 7}, End: Point{"06:00", 2}}, "2026-11-08 03:00", true},
		{"Saturday to Monday end", Rule{Start: Point{"22:00", 7}, End: Point{"06:00", 2}}, "2026-11-09 06:00", false},
		{"same weekday wraps week", Rule{Start: Point{"22:00", 1}, End: Point{"06:00", 1}}, "2026-11-09 06:00", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rule.Matches(instant(t, tc.at, "Asia/Jerusalem")); got != tc.want {
				t.Fatalf("match=%v, want %v", got, tc.want)
			}
		})
	}
	config := ScheduleConfig{Rules: []Rule{
		{Start: Point{"10:00", 1}, End: Point{"14:00", 1}, Mode: "first"},
		{Start: Point{"11:00", 1}, End: Point{"15:00", 1}, Mode: "second"},
	}}
	if index, ok := config.Match(instant(t, "2026-11-08 12:00", "UTC")); !ok || index != 0 {
		t.Fatalf("first matching rule lost priority: %d %v", index, ok)
	}
}

func TestDSTWindows(t *testing.T) {
	for _, tc := range []struct {
		name, at, start, end string
		want                 bool
	}{
		{"gap skips entire occurrence", "2026-03-08 03:15", "02:30", "04:00", false},
		{"gap end skips entire occurrence", "2026-03-08 01:30", "01:00", "02:30", false},
		{"previous week remains active before missing start", "2026-03-08 01:30", "02:30", "01:45", true},
		{"fold first occurrence", "2026-11-01 01:45", "01:30", "02:30", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Rule{Start: Point{tc.start, 1}, End: Point{tc.end, 1}}
			if got := r.Matches(instant(t, tc.at, "America/New_York")); got != tc.want {
				t.Fatalf("match=%v, want %v", got, tc.want)
			}
		})
	}
	loc, _ := time.LoadLocation("America/New_York")
	at, ok := ClockOnDate(instant(t, "2026-11-01 00:00", "UTC"), 90*time.Minute, loc)
	if !ok || at.Format(time.RFC3339) != "2026-11-01T01:30:00-04:00" {
		t.Fatalf("ambiguous time: %s %v", at, ok)
	}
	loc, _ = time.LoadLocation("Australia/Lord_Howe")
	if _, ok := ClockOnDate(instant(t, "2026-10-04 00:00", "UTC"), 135*time.Minute, loc); ok {
		t.Fatal("half-hour DST gap accepted")
	}
}

func TestConfigCompatibilityAndValidation(t *testing.T) {
	var c ScheduleConfig
	if err := json.Unmarshal([]byte(`[{"global_cfg":true,"disable_startup":true},{"start":{"t":" 8 : 00 ","d":1},"end":{"t":"10:00","d":1}}]`), &c); err != nil {
		t.Fatal(err)
	}
	if !c.DisableStartup || c.Rules[0].Mode != "default" || c.EventType != "hebcal.event" {
		t.Fatalf("legacy config: %+v", c)
	}
	copy, err := c.Validated()
	if err != nil {
		t.Fatal(err)
	}
	copy.Rules[0].Mode = "mutated"
	if c.Rules[0].Mode != "default" {
		t.Fatal("validation shared mutable rules")
	}
	for _, raw := range []string{
		`[]`, `null`, `{"rules":[],"typo":true}`,
		`[{"start":{"t":"24:00","d":1},"end":{"t":"10:00","d":1}}]`,
		`[{"start":{"t":"08:00","d":0},"end":{"t":"10:00","d":1}}]`,
		`[{"start":{"t":"08:00","d":1},"end":{"t":"08:00","d":1}}]`,
	} {
		if err := json.Unmarshal([]byte(raw), &c); err == nil {
			t.Fatalf("invalid config accepted: %s", raw)
		}
	}
	for i := 1; i <= 7; i++ {
		day, err := DayOfWeek(i)
		if err != nil || int(day) != i-1 {
			t.Fatalf("day %d: %v %v", i, day, err)
		}
	}
	if _, err := DayOfWeek(8); err == nil {
		t.Fatal("Sunday=8 accepted")
	}
}
