package appdgo

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"regexp"
)

var appID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// AppRequest contains copied HTTP inputs. Path is relative to /api/apps/{id}/.
// The handler executes in G1 and must return promptly, like every app callback.
type AppRequest struct {
	Method string
	Path   string
	Body   json.RawMessage
}

type AppResponse struct {
	Status int
	Body   json.RawMessage
}

type AppHTTPHandler func(*AppContext, AppRequest) (AppResponse, error)

// JSONResponse serializes an app-owned value before it leaves G1.
func JSONResponse(status int, value any) (AppResponse, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return AppResponse{}, err
	}
	if len(body) > maxSDKPayload {
		return AppResponse{}, errors.New("app response exceeds 64 KiB")
	}
	return AppResponse{Status: status, Body: body}, nil
}

// RequestApp bridges HTTP to an app's callback-scoped capabilities. No HTTP
// request, ResponseWriter, or mutable app object crosses the owner boundary.
func (r *Runtime) RequestApp(ctx context.Context, id string, request AppRequest) (AppResponse, error) {
	if len(request.Body) > maxSDKPayload || (len(request.Body) != 0 && !json.Valid(request.Body)) {
		return AppResponse{}, errors.New("app request must be JSON and no larger than 64 KiB")
	}
	request.Body = append(json.RawMessage(nil), request.Body...)
	v, err := r.call(ctx, func() (any, error) {
		a, ok := r.apps[id]
		if !ok || a.spec.HTTP == nil {
			return nil, ErrNotFound
		}
		if !a.initialized || a.err != "" {
			return nil, ErrNotReady
		}
		var response AppResponse
		handlerErr := errors.New("app handler did not complete")
		r.invoke(id, a.generation, func(c *AppContext) { response, handlerErr = a.spec.HTTP(c, request) })
		if handlerErr != nil {
			for _, sentinel := range []error{ErrNotFound, ErrNotReady, ErrBusy, ErrStopped} {
				if errors.Is(handlerErr, sentinel) {
					return nil, sentinel
				}
			}
			return nil, errors.New(r.redact(handlerErr.Error()))
		}
		if response.Status < 200 || response.Status > 599 || len(response.Body) > maxSDKPayload || !json.Valid(response.Body) {
			return nil, errors.New("app handler returned an invalid JSON response")
		}
		response.Body = append(json.RawMessage(nil), response.Body...)
		return response, nil
	})
	if err != nil {
		return AppResponse{}, err
	}
	return v.(AppResponse), nil
}

// AppUX returns immutable, concurrent-readable assets only. App state and
// handlers stay inside G1. Stopped app IDs no longer resolve to a filesystem.
func (r *Runtime) AppUX(ctx context.Context, id string) (fs.FS, error) {
	v, err := r.call(ctx, func() (any, error) {
		a, ok := r.apps[id]
		if !ok || a.spec.UX == nil {
			return nil, ErrNotFound
		}
		return a.spec.UX, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(fs.FS), nil
}
