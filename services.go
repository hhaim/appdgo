package appdgo

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"appdgo/internal/model"
)

const maxSDKPayload = 64 << 10

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ServiceCall describes an HA service command. Targets need not be read
// dependencies: only entities read or listened to require cache registration.
type ServiceCall struct {
	Domain         string
	Service        string
	Target         map[string]any
	Data           map[string]any
	ReturnResponse bool
}

// CallService copies inputs and admits a command immediately. done is invoked
// later in G1 with the operation status and HA result; it never blocks for HA.
func (c *AppContext) CallService(call ServiceCall, done Completion) (OperationHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	id, err := c.runtime.callService(call, "call_service")
	if err == nil {
		c.count("service")
	}
	if err == nil && done != nil {
		c.runtime.completions[id] = completionRecord{c.owner, c.generation, done}
	}
	return OperationHandle(id), err
}

// HANotify submits a message to Home Assistant's notify.notify service and logs
// admission and completion failures. An optional callback receives the later
// Home Assistant result.
func (c *AppContext) HANotify(message string, callbacks ...Completion) (OperationHandle, error) {
	const label = "Home Assistant notification"
	if len(callbacks) > 1 {
		err := errors.New("HANotify accepts at most one completion callback")
		c.LogError(label, err)
		return "", err
	}
	var done Completion
	if len(callbacks) == 1 {
		done = callbacks[0]
	}
	operation, err := c.CallService(ServiceCall{
		Domain: "notify", Service: "notify",
		Data: map[string]any{"message": message},
	}, func(c *AppContext, result OperationResult) {
		if result.Status != "acknowledged" {
			c.LogError(label, fmt.Errorf("%s: %s", result.Status, result.Error))
		}
		if done != nil {
			done(c, result)
		}
	})
	if err != nil {
		c.LogError(label, err)
	}
	return operation, err
}

// CallEntityService calls a service in the entity's own domain. Use CallService
// for services that dispatch through another domain or require additional data.
func (c *AppContext) CallEntityService(entity, service string, done Completion) (OperationHandle, error) {
	if !model.ValidEntity(entity) {
		return "", errors.New("valid entity required")
	}
	domain, _, _ := strings.Cut(entity, ".")
	return c.CallService(ServiceCall{
		Domain: domain, Service: service, Target: map[string]any{"entity_id": entity},
	}, done)
}

func copySDKMap(input map[string]any) (map[string]any, error) {
	if input == nil {
		return nil, nil
	}
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > maxSDKPayload {
		return nil, errors.New("SDK payload must be JSON and no larger than 64 KiB")
	}
	var copy map[string]any
	if err := json.Unmarshal(raw, &copy); err != nil {
		return nil, err
	}
	return copy, nil
}

func (r *Runtime) callService(call ServiceCall, kind string) (string, error) {
	if len(call.Domain) > 255 || len(call.Service) > 255 || !serviceName.MatchString(call.Domain) || !serviceName.MatchString(call.Service) {
		return "", errors.New("valid service domain and name are required")
	}
	if !r.status.Ready {
		return "", ErrNotReady
	}
	message := map[string]any{"type": "call_service", "domain": call.Domain, "service": call.Service}
	if call.Target != nil {
		message["target"] = call.Target
	}
	if call.Data != nil {
		message["service_data"] = call.Data
	}
	if call.ReturnResponse {
		message["return_response"] = true
	}
	message, err := copySDKMap(message)
	if err != nil {
		return "", err
	}
	id, err := r.newExecutionOperation(kind)
	if err != nil {
		return "", err
	}
	if _, err := r.send("service", message, id); err != nil {
		delete(r.operations, id)
		r.opOrder = r.opOrder[:len(r.opOrder)-1]
		return "", err
	}
	r.status.HAServiceCalls++
	return id, nil
}
