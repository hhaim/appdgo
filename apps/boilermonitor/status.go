package boilermonitor

import (
	"appdgo"
	"net/http"
	"time"
)

func (a *monitor) status(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	status := struct {
		Phase         phase     `json:"phase"`
		Restored      bool      `json:"restored"`
		Mode          mode      `json:"mode,omitempty"`
		WindowEnd     time.Time `json:"window_end,omitzero"`
		LastRejection string    `json:"last_rejection,omitempty"`
		NextEvening   time.Time `json:"next_evening,omitzero"`
		Latest        []reading `json:"latest"`
		Timezone      string    `json:"timezone"`
	}{
		Phase: waiting, Restored: a.restored, LastRejection: a.lastRejection, Latest: a.checkpoint.Latest,
	}
	if now, err := c.Now(); err == nil {
		status.Timezone = now.Location().String()
	}
	if a.window != nil {
		status.Phase, status.Mode, status.WindowEnd = a.window.phase, a.window.kind, a.window.end
	}
	if timer, err := c.InfoTimer(a.eveningTimer); err == nil {
		status.NextEvening = timer.Deadline
	}
	return appdgo.JSONResponse(http.StatusOK, status)
}
