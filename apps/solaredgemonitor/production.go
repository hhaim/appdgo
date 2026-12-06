package solaredgemonitor

import (
	"appdgo"
	"fmt"
	"strings"
	"time"
)

type productionDay struct {
	Date                                                        string
	Baseline, Last, Forecast                                    float64
	HasBaseline, HasReading, HasForecast, Incomplete, Evaluated bool
}

func localDate(now time.Time) string {
	return now.Format(time.DateOnly)
}

func (a *monitor) observeDay(c *appdgo.AppContext, now time.Time) {
	if date := localDate(now); date != a.day.Date {
		a.day = productionDay{Date: date}
	}
	day := &a.day
	e := a.config.Entities
	sun := a.sunState(c)
	lifetime, ok := measurement(read(c, e.Energy), "kWh")
	if ok && lifetime >= 0 {
		if day.HasReading && lifetime < day.Last {
			day.Incomplete = true
		}
		day.HasReading, day.Last = true, lifetime
		if !day.HasBaseline && sun == "below_horizon" {
			if sunrise, err := c.Sunrise(); err == nil && localDate(sunrise) == day.Date {
				day.Baseline, day.HasBaseline = lifetime, true
			}
		}
	}
	if sun == "above_horizon" && (!ok || lifetime < 0 || len(a.missingInputs(c)) > 0) {
		day.Incomplete = true
	}
}

func (a *monitor) checkYield(c *appdgo.AppContext, _ appdgo.TimerEvent) {
	now, _ := c.Now()
	a.observeDay(c, now)
	if a.day.Evaluated || a.sunState(c) != "below_horizon" {
		return
	}
	a.day.Evaluated = true
	e, limits := a.config.Entities, a.config.Limits
	total := a.day.Last - a.day.Baseline
	_, valid := measurement(read(c, e.Energy), "kWh")
	valid = valid && a.day.HasBaseline
	if e.DailyEnergy != "" {
		total, valid = measurement(read(c, e.DailyEnergy), "kWh")
	}
	if !valid || a.day.Incomplete || total < 0 {
		c.Log("SolarEdge daily yield check skipped for %s: incomplete production data", a.day.Date)
		return
	}
	weather := ""
	if cloud, _, ok := a.cloud(c, now); ok {
		weather = fmt.Sprintf(" Cloud cover at the check was %.0f%%.", cloud)
	}
	if a.history.Active[inverterFault] != nil || a.history.Active[gridIssue] != nil {
		c.Log("SolarEdge daily yield %.2f kWh for %s while an inverter or grid incident is active", total, a.day.Date)
		return
	}
	if total < limits.DailyFloor {
		a.finding(c, lowDailyYield, now, fmt.Sprintf("SolarEdge produced only %.2f kWh today", total),
			fmt.Sprintf("Below the %.2f kWh daily floor on %s.%s", limits.DailyFloor, a.day.Date, weather))
		return
	}
	expected := a.day.Forecast
	if a.day.HasForecast && expected > 0 && expected >= limits.MinForecast {
		shortfall := expected - total
		pct := 100 * shortfall / expected
		if shortfall > 0 && shortfall >= limits.MinShortfall && pct >= limits.MinShortfallPct {
			a.finding(c, belowForecastYield, now, fmt.Sprintf("SolarEdge produced %.0f%% less than forecast today", pct),
				fmt.Sprintf("Actual %.2f kWh, forecast %.2f kWh, shortfall %.2f kWh on %s.%s", total, expected, shortfall, a.day.Date, weather))
		}
	}
}

func weatherObservation(change appdgo.StateChange, previous, now time.Time) time.Time {
	if !change.New.Usable {
		return time.Time{}
	}
	if observed := weatherTimestamp(change.New); !observed.IsZero() {
		return observed
	}
	if change.New.Value != change.Old.Value {
		return now
	}
	return previous
}

func weatherTimestamp(state appdgo.StateSnapshot) time.Time {
	if value, ok := state.Attributes["observation_time"].(string); ok {
		observed, _ := time.Parse(time.RFC3339, value)
		return observed
	}
	return time.Time{}
}

func recent(now, sample time.Time, age time.Duration) bool {
	return !sample.IsZero() && !now.Before(sample) && now.Sub(sample) <= age
}

func (a *monitor) cloud(c *appdgo.AppContext, now time.Time) (float64, time.Duration, bool) {
	state := read(c, a.config.Entities.Cloud)
	observed := a.cloudObservedAt
	if timestamp := weatherTimestamp(state); !timestamp.IsZero() {
		observed = timestamp
	}
	cloud, ok := measurement(state, "%")
	return cloud, now.Sub(observed), ok && cloud >= 0 && cloud <= 100 && recent(now, observed, minutes(a.config.Limits.WeatherMaxAge))
}

func (a *monitor) powerCondition(c *appdgo.AppContext, now time.Time) (condition, string) {
	e, limits := a.config.Entities, a.config.Limits
	watts, ok := measurement(read(c, e.Power), "W")
	if ok && watts >= limits.LowPower && a.sunState(c) == "above_horizon" {
		return normal, ""
	}
	if !ok || len(a.missingInputs(c)) > 0 || a.faultState(c) != normal || read(c, e.GridStatus).Value != "on" {
		return insufficient, "inverter telemetry, grid, or fault state does not qualify"
	}
	elevation, ok := number(fmt.Sprint(read(c, sunEntity).Attributes["elevation"]))
	if a.sunState(c) != "above_horizon" || !ok || elevation < limits.MinElevation {
		return insufficient, "sun elevation is below the configured limit or unavailable"
	}
	cloud, age, ok := a.cloud(c, now)
	if !ok {
		return insufficient, "weather observation could not be verified as current"
	}
	if cloud > limits.MaxCloud {
		return insufficient, "cloud coverage exceeds the configured limit"
	}
	precipitation := read(c, e.Precipitation)
	observed := a.precipitationObservedAt
	if timestamp := weatherTimestamp(precipitation); !timestamp.IsZero() {
		observed = timestamp
	}
	kind := strings.ToLower(precipitation.Value)
	if recent(now, observed, minutes(limits.WeatherMaxAge)) && (strings.Contains(kind, "rain") || strings.Contains(kind, "snow")) {
		return insufficient, "precipitation was reported"
	}
	return abnormal, fmt.Sprintf("AC output %.0f W after %d minutes below %.0f W. Sun elevation %.0f°, cloud cover %.0f%% observed %d min ago, inverter grid status normal.",
		watts, limits.LowMinutes, limits.LowPower, elevation, cloud, int(age.Minutes()))
}
