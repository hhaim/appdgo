package simpletimeroff

import "appdgo"

// These handlers run in G1, with the same app object as state/timer callbacks.
// HTTP goroutines receive only the serialized response.
func (a *app) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	switch request.Path {
	case "status":
		if request.Method != "GET" {
			return appdgo.JSONResponse(405, map[string]string{"error": "use GET"})
		}
		return a.status(c)
	case "start":
		if request.Method != "POST" {
			return appdgo.JSONResponse(405, map[string]string{"error": "use POST"})
		}
		state, err := c.GetState(a.config.InputStart)
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		if !state.Usable {
			return appdgo.AppResponse{}, appdgo.ErrNotReady
		}
		if state.Value == "on" {
			if err := a.startTimer(c); err != nil {
				return appdgo.AppResponse{}, err
			}
			return a.status(c)
		}
		handle, err := c.TurnOn(a.config.InputStart, nil)
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		return appdgo.JSONResponse(202, map[string]any{"operation_id": handle})
	case "cancel":
		if request.Method != "POST" {
			return appdgo.JSONResponse(405, map[string]string{"error": "use POST"})
		}
		if err := a.cancelTimer(c); err != nil {
			return appdgo.AppResponse{}, err
		}
		return a.status(c)
	default:
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
}

func (a *app) status(c *appdgo.AppContext) (appdgo.AppResponse, error) {
	var timer *appdgo.TimerInfo
	if a.timer != "" {
		info, err := c.InfoTimer(a.timer)
		if err == nil {
			timer = &info
		}
	}
	states := make([]appdgo.StateSnapshot, 0, len(a.config.Switches)+2)
	for _, entity := range append([]string{a.config.InputStart, a.config.InputTime}, a.config.Switches...) {
		if state, err := c.GetState(entity); err == nil {
			states = append(states, state)
		}
	}
	return appdgo.JSONResponse(200, struct {
		Config  Config                 `json:"config"`
		Running bool                   `json:"running"`
		Timer   *appdgo.TimerInfo      `json:"timer"`
		States  []appdgo.StateSnapshot `json:"states"`
	}{a.config, timer != nil, timer, states})
}
