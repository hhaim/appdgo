package appdgo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"appdgo/internal/model"
	"appdgo/internal/storage"
)

type PageFireInput struct {
	ExpectedRevision int64   `json:"expected_revision"`
	URL              string  `json:"url"`
	Key              *string `json:"ingestion_key,omitempty"`
	Enabled          bool    `json:"enabled"`
}
type PageFireView struct {
	Revision      int64  `json:"revision"`
	URL           string `json:"url"`
	Enabled       bool   `json:"enabled"`
	KeyConfigured bool   `json:"key_configured"`
}
type PageFireEvent struct {
	EventID               string `json:"event_id"`
	IncidentKey           string `json:"incident_key"`
	Event                 string `json:"event"`
	Severity              string `json:"severity,omitempty"`
	Summary               string `json:"summary,omitempty"`
	Details               string `json:"details,omitempty"`
	RepeatIntervalSeconds int    `json:"repeat_interval_seconds,omitempty"`
}
type pageFireReceipt struct {
	EventID    string `json:"event_id"`
	AlertID    string `json:"alert_id,omitempty"`
	Status     string `json:"status"`
	Deliveries int    `json:"deliveries"`
}
type notificationJob struct {
	epoch    uint64
	id       string
	settings model.PageFireSettings
	event    PageFireEvent
}
type notificationResult struct {
	epoch             uint64
	id, status, error string
	receipt           json.RawMessage
	backgroundLog     string
	httpStatus        int
}

func validatePageFireURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("PageFire needs an HTTP(S) base URL without credentials, query or fragment")
	}
	return nil
}
func (r *Runtime) PageFireSettings(ctx context.Context) (PageFireView, error) {
	v, err := r.call(ctx, func() (any, error) {
		s := r.pagefire
		return PageFireView{s.Revision, s.URL, s.Enabled, s.Key != ""}, nil
	})
	if err != nil {
		return PageFireView{}, err
	}
	return v.(PageFireView), nil
}
func (r *Runtime) SavePageFireSettings(ctx context.Context, in PageFireInput) (string, error) {
	if in.Key != nil {
		copy := *in.Key
		in.Key = &copy
	}
	v, err := r.call(ctx, func() (any, error) {
		if in.ExpectedRevision != r.pagefire.Revision {
			return nil, storage.ErrConflict
		}
		s := model.PageFireSettings{URL: strings.TrimRight(strings.TrimSpace(in.URL), "/"), Key: r.pagefire.Key, Enabled: in.Enabled}
		if in.Key != nil {
			s.Key = strings.TrimSpace(*in.Key)
			if s.Key == "" {
				return nil, errors.New("an empty replacement ingestion key is not allowed")
			}
		}
		if s.URL != "" {
			if err := validatePageFireURL(s.URL); err != nil {
				return nil, err
			}
		}
		if strings.ContainsAny(s.Key, " \t\r\n") || len(s.Key) > 4096 {
			return nil, errors.New("invalid ingestion key")
		}
		if s.Enabled && (s.URL == "" || s.Key == "") {
			return nil, errors.New("PageFire URL and ingestion key are required when enabled")
		}
		return r.persist("save_pagefire_settings", func(db *sql.DB) (any, error) { return storage.SavePageFire(db, s, in.ExpectedRevision) }, func(result storage.Result) { r.pagefire = result.Value.(model.PageFireSettings) })
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func validatePageFireEvent(event *PageFireEvent) error {
	if strings.TrimSpace(event.EventID) == "" || len(event.EventID) > 128 || strings.TrimSpace(event.IncidentKey) == "" || len(event.IncidentKey) > 256 {
		return errors.New("event ID and incident key are required and must fit PageFire limits")
	}
	if event.Event != "start" && event.Event != "stop" && event.Event != "info" {
		return errors.New("PageFire event must be start, stop or info")
	}
	if event.Event == "info" && event.Severity == "" {
		event.Severity = "low"
	}
	if event.Event != "stop" && (event.Severity != "low" && event.Severity != "mid" && event.Severity != "high") {
		return errors.New("PageFire severity must be low, mid or high")
	}
	if (event.Event != "stop" && strings.TrimSpace(event.Summary) == "") || len(event.Summary) > 500 || len(event.Details) > 10000 {
		return errors.New("notification needs a summary of at most 500 characters and details of at most 10000 characters")
	}
	if event.Event == "start" && event.Severity == "high" {
		if event.RepeatIntervalSeconds == 0 {
			event.RepeatIntervalSeconds = 300
		}
		if event.RepeatIntervalSeconds < 300 {
			return errors.New("high-start repeat interval must be at least 300 seconds")
		}
	} else if event.RepeatIntervalSeconds != 0 {
		return errors.New("repeat interval applies only to high start events")
	}
	return nil
}

// Notify sends a low-severity info event through the configured PageFire sink.
func (c *AppContext) Notify(summary string, done Completion) (OperationHandle, error) {
	return c.NotifyPageFire(PageFireEvent{Event: "info", IncidentKey: "notifications", Summary: summary}, done)
}

// NotifyHigh sends a one-shot high-severity info event through PageFire.
// Details and the completion callback are optional.
func (c *AppContext) NotifyHigh(summary, details string, done Completion) (OperationHandle, error) {
	return c.NotifyPageFire(PageFireEvent{
		Event:       "info",
		Severity:    "high",
		IncidentKey: "notifications",
		Summary:     summary,
		Details:     details,
	}, done)
}

// NotifyPageFire namespaces incident/event IDs by app instance. The copied job
// runs on an HTTP worker; a later G1 completion reports the ingestion receipt.
func (c *AppContext) NotifyPageFire(event PageFireEvent, done Completion) (OperationHandle, error) {
	event, err := c.prepareNotification(event)
	if err != nil {
		return "", err
	}
	id, err := c.runtime.notify(event)
	if err != nil {
		return "", err
	}
	return c.notificationHandle(id, done), nil
}

func (c *AppContext) prepareNotification(event PageFireEvent) (PageFireEvent, error) {
	if err := c.check(); err != nil {
		return event, err
	}
	if !c.runtime.status.Ready {
		return event, ErrNotReady
	}
	if strings.TrimSpace(event.IncidentKey) == "" {
		return event, errors.New("incident key is required")
	}
	if event.EventID == "" {
		event.EventID = c.runtime.id("notice")
	}
	event.EventID = c.owner + "/" + event.EventID
	event.IncidentKey = c.owner + "/" + event.IncidentKey
	return event, nil
}

func (c *AppContext) notificationHandle(id string, done Completion) OperationHandle {
	c.count("notify")
	if done != nil {
		c.runtime.completions[id] = completionRecord{c.owner, c.generation, done}
	}
	return OperationHandle(id)
}
func (r *Runtime) notify(event PageFireEvent) (string, error) {
	return r.admitNotification(event, false)
}
func (r *Runtime) notifyService(event PageFireEvent) (string, error) {
	return r.admitNotification(event, true)
}
func (r *Runtime) admitNotification(event PageFireEvent, service bool) (string, error) {
	if !r.pagefire.Enabled {
		return "", errors.New("PageFire notifications are disabled")
	}
	if err := validatePageFireEvent(&event); err != nil {
		return "", err
	}
	allocate := r.newExecutionOperation
	if service {
		allocate = r.newOperation
	}
	id, err := allocate("pagefire_notification")
	if err != nil {
		return "", err
	}
	epoch := r.epoch
	lane := r.notifyJobs
	if service {
		epoch = 0
		lane = r.serviceNotifyJobs
	} else {
		body, _ := json.Marshal(event)
		if err := r.reserveCommand(id, len(body)); err != nil {
			r.rollbackCommand(id)
			return "", err
		}
	}
	select {
	case lane <- notificationJob{epoch: epoch, id: id, settings: r.pagefire, event: event}:
		return id, nil
	default:
		r.rollbackCommand(id)
		r.status.CommandsRejected++
		return "", ErrBusy
	}
}
func (r *Runtime) TestPageFire(ctx context.Context) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		return r.notifyService(PageFireEvent{EventID: r.id("test"), IncidentKey: "appdgo/connection-test", Event: "info", Summary: "AppDGo test notification"})
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func newNotificationClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func runNotifications(ctx context.Context, jobs <-chan notificationJob, results chan<- notificationResult, epochs <-chan uint64, serviceJobs <-chan notificationJob) {
	client := newNotificationClient()
	defer client.CloseIdleConnections()
	var epoch uint64
	process := func(job notificationJob) bool {
		if job.epoch != 0 {
			epoch = max(epoch, job.epoch)
		}
		result := notificationResult{epoch: job.epoch, id: job.id, status: "cancelled", error: "obsolete automation execution"}
		if job.epoch == 0 || job.epoch >= epoch {
			result = sendNotification(ctx, client, job, nil)
			result.epoch = job.epoch
		}
		select {
		case results <- result:
			return true
		case <-ctx.Done():
			return false
		}
	}
	for {
		select {
		case job := <-serviceJobs:
			if !process(job) {
				return
			}
			continue
		default:
		}
		select {
		case <-ctx.Done():
			return
		case next := <-epochs:
			epoch = max(epoch, next)
		case job := <-serviceJobs:
			if !process(job) {
				return
			}
		case job := <-jobs:
			if !process(job) {
				return
			}
		}
	}
}
func sendNotification(ctx context.Context, client *http.Client, job notificationJob, jpeg []byte) notificationResult {
	result := notificationResult{id: job.id, epoch: job.epoch, status: "unknown"}
	body, contentType, err := pageFireBody(job.event, jpeg)
	if err != nil {
		result.status, result.error = "failed", "could not encode PageFire notification"
		return result
	}
	request, err := http.NewRequestWithContext(ctx, "POST", job.settings.URL+"/api/v1/events", bytes.NewReader(body))
	if err != nil {
		result.status = "failed"
		result.error = "invalid PageFire endpoint"
		return result
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Authorization", "Bearer "+job.settings.Key)
	response, err := client.Do(request)
	if err != nil {
		result.error = "PageFire request interrupted; delivery outcome is unknown"
		return result
	}
	defer response.Body.Close()
	result.httpStatus = response.StatusCode
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		result.status = "failed"
		result.error = fmt.Sprintf("PageFire rejected notification (HTTP %d)", response.StatusCode)
		return result
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxSDKPayload+1))
	var receipt pageFireReceipt
	if err != nil || len(raw) > maxSDKPayload || json.Unmarshal(raw, &receipt) != nil || receipt.EventID != job.event.EventID || !slicesContainsReceipt(receipt.Status) {
		result.error = "PageFire accepted the request but returned an invalid receipt; outcome is unknown"
		return result
	}
	result.status = "acknowledged"
	result.receipt, _ = json.Marshal(receipt)
	return result
}
func slicesContainsReceipt(status string) bool {
	return status == "applied" || status == "already_seen" || status == "duplicate_active" || status == "not_active"
}
func (r *Runtime) handleNotificationResult(result notificationResult) {
	if result.backgroundLog != "" {
		if result.epoch == r.epoch {
			r.log("%s", result.backgroundLog)
		}
		return
	}
	r.releaseCommandTransport(result.id)
	if result.id == r.recoveryNotification && result.status != "acknowledged" {
		r.status.RecoveryNotificationError = r.redact(result.error)
		r.log("restart notification failed: %s", r.status.RecoveryNotificationError)
	}
	if result.epoch != 0 && result.epoch != r.epoch {
		r.status.CommandsDiscarded++
		return
	}
	if operation, ok := r.operations[result.id]; ok && operation.FinishedAt == nil {
		operation.Result = append(json.RawMessage(nil), result.receipt...)
		r.operations[result.id] = operation
	}
	r.finish(result.id, result.status, result.error)
}
