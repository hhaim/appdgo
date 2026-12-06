package generalmonitornotification

import (
	"appdgo"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

type deliveryStatus string

const (
	queued         deliveryStatus = "queued"
	sending        deliveryStatus = "sending"
	retrying       deliveryStatus = "retrying"
	skipped        deliveryStatus = "skipped"
	failed         deliveryStatus = "failed"
	outcomeUnknown deliveryStatus = "outcome_unknown"
	haAcknowledged deliveryStatus = "ha_acknowledged"
)

type binding struct {
	route     routeConfig
	pending   *episode
	last      *delivery
	reconcile bool
}

type delivery struct {
	Opening  notification `json:"opening"`
	Recovery notification `json:"recovery,omitzero"`
}

type notification struct {
	Status   deliveryStatus `json:"status"`
	Possible bool           `json:"possible,omitempty"`
	Attempts int            `json:"attempts,omitempty"`
	Due      time.Time      `json:"due,omitzero"`
	Error    string         `json:"error,omitempty"`
}

func (n notification) pending() bool { return n.Status == queued || n.Status == retrying }
func (n notification) unsettled() bool {
	return n.pending() || n.Status == sending || n.Status == outcomeUnknown || n.Status == failed
}

func (b *binding) native(r *rule) bool        { return b.route.Type == "pagefire" && r.Priority == "high" }
func (b *binding) wantsRecovery(r *rule) bool { return b.native(r) || r.NotifyRecovery }

func (a *monitor) reconcile(c *appdgo.AppContext, e *evaluation, now time.Time) {
	for _, b := range e.routes {
		if !b.reconcile || b.pending != nil {
			continue
		}
		b.reconcile = false
		b.pending = &episode{
			ID: rand.Text(), Recovered: now, Reconcile: true,
			Recovery:   "The monitored condition cleared for " + e.entity + ".",
			Deliveries: map[string]*delivery{b.route.ID: {Recovery: notification{Status: queued}}},
		}
		c.Log("general monitor reconciling prior PageFire incident rule=%s sensor=%s route=%s", e.rule.ID, e.entity, b.route.ID)
	}
}

func (a *monitor) pumpRoutes(c *appdgo.AppContext, e *evaluation) {
	for _, b := range e.routes {
		a.pump(c, e, b)
	}
}

func (a *monitor) pump(c *appdgo.AppContext, e *evaluation, b *binding) {
	if row := b.pending; row != nil {
		d := row.Deliveries[b.route.ID]
		if d.Opening.Status == sending || d.Recovery.Status == sending {
			return
		}
		if d.Recovery.Status == "" && b.wantsRecovery(e.rule) && (d.Opening.Possible || b.reconcile) {
			d.Recovery.Status = queued
		}
		if d.Opening.pending() {
			d.Opening.Status, d.Opening.Due = skipped, time.Time{}
			if d.Opening.Possible {
				d.Opening.Status = outcomeUnknown
			}
		}
		if d.Recovery.pending() {
			b.reconcile = false
			a.send(c, e, b, row, &d.Recovery, true)
			return
		}
		b.last = d
		b.pending = nil
	}
	if e.active != nil && e.evaluated && e.unavailable == "" {
		opening := &e.active.Deliveries[b.route.ID].Opening
		if opening.pending() {
			a.send(c, e, b, e.active, opening, false)
		}
	}
}

func (a *monitor) send(c *appdgo.AppContext, e *evaluation, b *binding, row *episode, n *notification, recovery bool) {
	now, _ := c.Now()
	if now.Before(n.Due) {
		a.wakeRetry(c, n.Due)
		return
	}
	n.Attempts++
	n.Status, n.Due = sending, time.Time{}
	message, suffix := row.Summary, "start"
	if recovery {
		message, suffix = row.Recovery, "stop"
	}
	var kind string
	done := func(c *appdgo.AppContext, result appdgo.OperationResult) {
		a.settle(c, e, b, row, n, kind, result)
	}
	var err error
	if b.route.Type == "pagefire" {
		key := fmt.Sprintf("gm/%s/%x/%s", e.rule.ID, sha256.Sum256([]byte(e.entity)), b.route.ID)
		kind = suffix
		if !b.native(e.rule) {
			kind = "info"
			key += "/" + row.ID
			if e.rule.NotifyRecovery {
				message = strings.ToUpper(suffix) + " · " + message
			}
		}
		severity := e.rule.Priority
		if kind == "stop" {
			severity = ""
		}
		_, err = c.NotifyPageFire(appdgo.PageFireEvent{
			EventID: row.ID + "-" + b.route.ID + "-" + suffix, IncidentKey: key,
			Event: kind, Severity: severity, Summary: message,
		}, done)
	} else {
		call := appdgo.ServiceCall{
			Domain: "notify", Service: strings.TrimPrefix(b.route.Service, "notify."),
			Data: map[string]any{"message": "[" + strings.ToUpper(e.rule.Priority) + "] " + message},
		}
		if b.route.Target != "" {
			call.Target = map[string]any{"entity_id": b.route.Target}
		}
		_, err = c.CallService(call, done)
	}
	if err != nil {
		retry := b.route.Type == "pagefire" || n.Attempts < 3 && (errors.Is(err, appdgo.ErrBusy) || errors.Is(err, appdgo.ErrNotReady))
		a.deliveryError(c, e, b, n, err, false, retry)
		if !retry {
			a.pump(c, e, b)
		}
		return
	}
	c.Log("general monitor submitted %s rule=%s sensor=%s route=%s episode=%s attempt=%d", suffix, e.rule.ID, e.entity, b.route.ID, row.ID, n.Attempts)
}

func (a *monitor) settle(c *appdgo.AppContext, e *evaluation, b *binding, row *episode, n *notification, kind string, result appdgo.OperationResult) {
	var receipt struct{ Status deliveryStatus }
	if result.Status == "acknowledged" {
		if kind == "" {
			receipt.Status = haAcknowledged
		} else if json.Unmarshal(result.Result, &receipt) != nil || !validReceipt(kind, receipt.Status) {
			receipt.Status = ""
			result.Status, result.Error = "unknown", "unexpected PageFire receipt"
		}
	}
	if receipt.Status != "" {
		n.Status, n.Possible, n.Error = receipt.Status, true, ""
		if kind == "start" || kind == "stop" {
			b.reconcile = false
		}
		if !row.Reconcile || receipt.Status == "applied" {
			_ = c.Inc("notifications_acknowledged_total", 1)
		}
		c.Log("general monitor receipt rule=%s sensor=%s route=%s episode=%s status=%s", e.rule.ID, e.entity, b.route.ID, row.ID, receipt.Status)
	} else {
		unknown := result.Status != "failed"
		err := fmt.Errorf("%s: %s", result.Status, result.Error)
		a.deliveryError(c, e, b, n, err, unknown, b.route.Type == "pagefire")
	}
	a.pump(c, e, b)
}

func validReceipt(kind string, status deliveryStatus) bool {
	return status == "applied" || status == "already_seen" || kind == "start" && status == "duplicate_active" || kind == "stop" && status == "not_active"
}

func (a *monitor) deliveryError(c *appdgo.AppContext, e *evaluation, b *binding, n *notification, err error, unknown, retry bool) {
	_ = c.Inc("notification_attempt_failures_total", 1)
	c.LogError(fmt.Sprintf("general monitor notification rule=%s sensor=%s route=%s attempt=%d", e.rule.ID, e.entity, b.route.ID, n.Attempts), err)
	n.Error = limitText(err.Error(), 100)
	n.Possible = n.Possible || unknown
	n.Status = failed
	if unknown {
		n.Status = outcomeUnknown
	}
	if retry {
		now, _ := c.Now()
		backoff := min(5*time.Second<<min(n.Attempts-1, 4), time.Minute)
		n.Status, n.Due = retrying, now.Add(backoff)
		a.wakeRetry(c, n.Due)
	}
}

func (a *monitor) wakeRetry(c *appdgo.AppContext, due time.Time) {
	if armed, err := a.retry.Info(c); err == nil && !armed.Deadline.After(due) {
		return
	}
	now, _ := c.Now()
	if err := a.retry.Start(c, max(due.Sub(now), time.Millisecond), func(c *appdgo.AppContext) {
		for _, e := range a.evaluations {
			a.pumpRoutes(c, e)
		}
	}); err != nil {
		c.LogError("general monitor cannot schedule notification retry", err)
	}
}
