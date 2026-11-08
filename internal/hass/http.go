package hass

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"appdgo/internal/model"
)

type StateWriteJob struct {
	Epoch    uint64
	ID       string
	Settings model.Settings
	Entity   string
	Body     json.RawMessage
	Context  context.Context
}
type StateWriteResult struct {
	Epoch             uint64
	ID, Status, Error string
	Body              json.RawMessage
}

// RunStateWrites only performs ordered HTTP I/O. Cache/operation ownership and
// callback delivery remain in G1. Cancelled queued jobs are never transmitted.
func RunStateWrites(ctx context.Context, jobs <-chan StateWriteJob, results chan<- StateWriteResult, epochQueues ...<-chan uint64) {
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	var epochs <-chan uint64
	if len(epochQueues) > 0 {
		epochs = epochQueues[0]
	}
	var epoch uint64
	for {
		select {
		case <-ctx.Done():
			return
		case next := <-epochs:
			epoch = max(epoch, next)
		case job := <-jobs:
			epoch = max(epoch, job.Epoch)
			result := StateWriteResult{ID: job.ID, Epoch: job.Epoch, Status: "cancelled", Error: "obsolete automation execution"}
			if job.Epoch >= epoch {
				result = writeState(client, job)
				result.Epoch = job.Epoch
			}
			select {
			case results <- result:
			case <-ctx.Done():
				return
			}
		}
	}
}

func writeState(client *http.Client, job StateWriteJob) StateWriteResult {
	result := StateWriteResult{ID: job.ID, Status: "unknown"}
	if job.Context.Err() != nil {
		result.Status = "cancelled"
		result.Error = "state write cancelled before transmission"
		return result
	}
	endpoint := strings.TrimRight(job.Settings.URL, "/") + "/api/states/" + url.PathEscape(job.Entity)
	request, err := http.NewRequestWithContext(job.Context, http.MethodPost, endpoint, bytes.NewReader(job.Body))
	if err != nil {
		result.Status = "failed"
		result.Error = "invalid HA state-write endpoint"
		return result
	}
	request.Header.Set("Authorization", "Bearer "+job.Settings.AccessToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		result.Error = "HA state write interrupted; remote outcome is unknown"
		return result
	}
	defer response.Body.Close()
	if response.StatusCode != 200 && response.StatusCode != 201 {
		result.Status = "failed"
		result.Error = fmt.Sprintf("HA rejected state write (HTTP %d)", response.StatusCode)
		return result
	}
	const limit = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	var state struct {
		EntityID string  `json:"entity_id"`
		State    *string `json:"state"`
	}
	if err != nil || len(body) > limit || json.Unmarshal(body, &state) != nil || state.EntityID != job.Entity || state.State == nil {
		result.Error = "HA accepted the state write but returned an invalid receipt; outcome is unknown"
		return result
	}
	result.Status = "acknowledged"
	result.Body = body
	return result
}
