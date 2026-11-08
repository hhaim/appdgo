package appdgo

import (
	"context"
	"encoding/json"
	"errors"

	"appdgo/internal/hass"
	"appdgo/internal/model"
)

// StateWrite changes HA's representation, not the physical device. Omitted
// Attributes leaves attribute handling to HA; supplied attributes replace it.
type StateWrite struct {
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes,omitempty"`
	ForceUpdate bool           `json:"force_update,omitempty"`
}
type stateWritePending struct {
	owner      string
	generation uint64
	cancel     context.CancelFunc
}

// SetState copies a bounded request and returns immediately. Only the HA state
// subscription can change GetState's cache; an HTTP receipt never does so.
func (c *AppContext) SetState(entity string, write StateWrite, done Completion) (OperationHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	r := c.runtime
	if !r.status.Ready || r.sessionContext == nil {
		return "", ErrNotReady
	}
	if !model.ValidEntity(entity) || len(write.State) > 255 {
		return "", errors.New("valid entity and state of at most 255 bytes required")
	}
	payload := map[string]any{"state": write.State}
	if write.Attributes != nil {
		payload["attributes"] = write.Attributes
	}
	if write.ForceUpdate {
		payload["force_update"] = true
	}
	body, err := json.Marshal(payload)
	if err != nil || len(body) > maxSDKPayload {
		return "", errors.New("state write must be JSON and no larger than 64 KiB")
	}
	id, err := r.newExecutionOperation("set_state")
	if err != nil {
		return "", err
	}
	if err := r.reserveCommand(id, len(body)); err != nil {
		r.rollbackCommand(id)
		return "", err
	}
	ctx, cancel := context.WithCancel(r.sessionContext)
	job := hass.StateWriteJob{Epoch: r.epoch, ID: id, Settings: r.settings, Entity: entity, Body: body, Context: ctx}
	select {
	case r.stateWriteJobs <- job:
		r.stateWrites[id] = stateWritePending{c.owner, c.generation, cancel}
		c.count("write")
		if done != nil {
			r.completions[id] = completionRecord{c.owner, c.generation, done}
		}
		return OperationHandle(id), nil
	default:
		cancel()
		r.rollbackCommand(id)
		r.status.CommandsRejected++
		return "", ErrBusy
	}
}

func (r *Runtime) handleStateWrite(result hass.StateWriteResult) {
	r.releaseCommandTransport(result.ID)
	if result.Epoch != r.epoch {
		r.status.CommandsDiscarded++
		return
	}
	pending, ok := r.stateWrites[result.ID]
	if !ok {
		return
	}
	pending.cancel()
	delete(r.stateWrites, result.ID)
	if op, ok := r.operations[result.ID]; ok && op.FinishedAt == nil {
		op.Result = append(json.RawMessage(nil), result.Body...)
		r.operations[result.ID] = op
	}
	r.finish(result.ID, result.Status, result.Error)
}

func (r *Runtime) cancelStateWrites(owner string) {
	for id, pending := range r.stateWrites {
		if owner == "" || pending.owner == owner {
			pending.cancel()
			delete(r.stateWrites, id)
			r.finish(id, "unknown", "state write cancelled; a request already in flight may have executed")
		}
	}
}
