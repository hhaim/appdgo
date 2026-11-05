package eventservice

import "appdgo"

func (a *app) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	switch request.Path {
	case "status":
		if request.Method != "GET" {
			return appdgo.JSONResponse(405, map[string]string{"error": "use GET"})
		}
		return appdgo.JSONResponse(200, struct {
			EventType   string                 `json:"event_type"`
			At          string                 `json:"at"`
			EntityID    string                 `json:"entity_id"`
			Service     string                 `json:"service"`
			Invocations uint64                 `json:"invocations"`
			Operation   appdgo.OperationHandle `json:"last_operation"`
			Status      string                 `json:"last_status"`
		}{a.config.EventType, a.config.At, a.config.EntityID, a.config.Domain + "." + a.config.Service, a.invocations, a.lastOperation, a.lastStatus})
	case "trigger":
		if request.Method != "POST" {
			return appdgo.JSONResponse(405, map[string]string{"error": "use POST"})
		}
		handle, err := a.call(c)
		if err != nil {
			return appdgo.AppResponse{}, err
		}
		return appdgo.JSONResponse(202, map[string]any{"operation_id": handle})
	default:
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
}
