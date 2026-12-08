package boilermonitor

import (
	"appdgo"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type reading struct {
	Kind       mode       `json:"mode"`
	Month      time.Month `json:"month"`
	Score      float64    `json:"score"`
	End        time.Time  `json:"measured_at"`
	ReportDate string     `json:"report_date"`
}

type checkpoint struct {
	Inputs      inputs    `json:"inputs"`
	Minima      []reading `json:"daily_minima,omitempty"`
	Latest      []reading `json:"latest,omitempty"`
	LastAttempt string    `json:"last_notification_attempt,omitempty"`
}

func dateOf(at time.Time) string { return at.Format(time.DateOnly) }

func eveningCutoff(at time.Time) time.Time {
	year, month, day := at.Date()
	return time.Date(year, month, day, 20, 0, 0, 0, at.Location())
}

func reportDate(at time.Time) string {
	cutoff := eveningCutoff(at)
	if !at.Before(cutoff) {
		cutoff = cutoff.AddDate(0, 0, 1)
	}
	return dateOf(cutoff)
}

func (a *monitor) restore(c *appdgo.AppContext) {
	retry := func(c *appdgo.AppContext, err error) {
		c.LogError("loading boiler monitor checkpoint", err)
		if _, err := c.RunIn(5*time.Second, func(c *appdgo.AppContext, _ appdgo.TimerEvent) {
			a.restore(c)
		}); err != nil {
			c.LogError("scheduling boiler monitor checkpoint load", err)
		}
	}
	if err := c.LoadAppState(func(c *appdgo.AppContext, raw json.RawMessage, err error) {
		var saved checkpoint
		if err == nil && len(raw) > 0 {
			err = json.Unmarshal(raw, &saved)
		}
		if err != nil {
			retry(c, err)
			return
		}
		if saved.Inputs != a.config.inputs {
			saved = checkpoint{Inputs: a.config.inputs, LastAttempt: saved.LastAttempt}
		}
		now, _ := c.Now()
		saved.prune(dateOf(now))
		a.checkpoint = saved
		a.restored = true
	}); err != nil {
		retry(c, err)
	}
}

func (saved *checkpoint) prune(today string) {
	saved.Minima = slices.DeleteFunc(saved.Minima, func(item reading) bool { return item.ReportDate < today })
}

func (a *monitor) storeReading(c *appdgo.AppContext, item reading) {
	now, _ := c.Now()
	a.checkpoint.prune(dateOf(now))
	latest := &a.checkpoint.Latest
	if index := slices.IndexFunc(*latest, func(prev reading) bool { return prev.Kind == item.Kind }); index >= 0 {
		(*latest)[index] = item
	} else {
		*latest = append(*latest, item)
	}
	minima := &a.checkpoint.Minima
	index := slices.IndexFunc(*minima, func(prev reading) bool {
		return prev.Kind == item.Kind && prev.Month == item.Month && prev.ReportDate == item.ReportDate
	})
	if index < 0 {
		*minima = append(*minima, item)
	} else if (*minima)[index].Score > item.Score {
		(*minima)[index] = item
	}
	a.saveReading(c)
}

func (a *monitor) persist(c *appdgo.AppContext, done appdgo.Completion) error {
	body, err := json.Marshal(a.checkpoint)
	if err != nil {
		return err
	}
	_, err = c.SaveAppState(body, done)
	return err
}

func (a *monitor) saveReading(c *appdgo.AppContext) {
	retry := func(c *appdgo.AppContext, err error) {
		c.LogError("saving boiler monitor readings", err)
		if a.saveRetry != "" {
			return
		}
		a.saveRetry, err = c.RunIn(5*time.Second, func(c *appdgo.AppContext, event appdgo.TimerEvent) {
			if event.Handle == a.saveRetry {
				a.saveRetry = ""
				a.saveReading(c)
			}
		})
		if err != nil {
			c.LogError("scheduling boiler monitor checkpoint save", err)
		}
	}
	if err := a.persist(c, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if result.Status != "completed" {
			retry(c, fmt.Errorf("checkpoint status %s", result.Status))
		}
	}); err != nil {
		retry(c, err)
	}
}

func (a *monitor) evening(c *appdgo.AppContext, event appdgo.TimerEvent) {
	now, _ := c.Now()
	cutoff := eveningCutoff(now)
	today := dateOf(cutoff)
	if event.Handle != a.eveningTimer || !a.restored || now.Before(cutoff) || now.Sub(cutoff) >= time.Minute ||
		a.checkpoint.LastAttempt == today {
		return
	}
	var low []string
	for _, kind := range []mode{electric, solar} {
		var selected *reading
		var selectedLimit float64
		for _, item := range a.checkpoint.Minima {
			if item.Kind != kind || item.ReportDate != today {
				continue
			}
			_, limit := a.config.limits(kind, item.Month)
			if limit != nil && item.Score < *limit && (selected == nil || item.Score < selected.Score) {
				selected, selectedLimit = &item, *limit
			}
		}
		if selected != nil {
			low = append(low, fmt.Sprintf("%s %.4g below %.4g °C/h", kind, selected.Score, selectedLimit))
		}
	}
	if len(low) == 0 {
		return
	}
	message := "Boiler heating was below its limits (" + strings.Join(low, ", ") + ")."
	a.checkpoint.LastAttempt = today
	// Acknowledge the durable attempt before handing a request to Home Assistant.
	if err := a.persist(c, func(c *appdgo.AppContext, result appdgo.OperationResult) {
		if !logFailure(c, "recording evening boiler notification attempt", result, "completed") {
			return
		}
		now, _ := c.Now()
		if !recent(now, cutoff, time.Minute) {
			return
		}
		// HANotify logs submission and completion failures.
		_, _ = c.HANotify(message, func(c *appdgo.AppContext, result appdgo.OperationResult) {
			if result.Status == "acknowledged" {
				_ = c.Inc("evening_notifications_total", 1)
				c.Log("boiler monitor evening notification acknowledged")
			}
		})
	}); err != nil {
		c.LogError("recording evening boiler notification attempt", err)
	}
}

func logFailure(c *appdgo.AppContext, action string, result appdgo.OperationResult, expected string) bool {
	if result.Status == expected {
		return true
	}
	c.LogError(action, fmt.Errorf("operation status %s", result.Status))
	return false
}
