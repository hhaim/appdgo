package solaredgemonitor

import (
	"appdgo"
	"net/http"
	"time"
)

func (a *monitor) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "dashboard-status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != http.MethodGet {
		return appdgo.JSONResponse(http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
	}
	now, err := c.Now()
	if err != nil {
		return appdgo.AppResponse{}, err
	}
	a.history.prune(now)
	status := "all_clear"
	grid := read(c, a.config.Entities.GridStatus).Value
	if len(a.history.Active) > 0 {
		status = "issues"
	} else if len(a.missingInputs(c)) > 0 || (grid != "on" && grid != "off") {
		status = "unknown"
	} else if grid == "off" {
		status = "checking"
	}
	var weekly dayCounts
	for _, day := range a.history.Days {
		weekly.Issues += day.Issues
		weekly.Escalations += day.Escalations
	}
	return appdgo.JSONResponse(http.StatusOK, struct {
		Status        string             `json:"status"`
		Open          int                `json:"open"`
		Weekly        dayCounts          `json:"weekly"`
		Recent        []*issue           `json:"recent"`
		GapAt         time.Time          `json:"gap_at,omitzero"`
		Timezone      string             `json:"timezone"`
		Notifications map[issueKind]bool `json:"notifications"`
	}{
		Status: status, Open: len(a.history.Active), Weekly: weekly, Recent: a.history.Recent,
		GapAt: a.history.GapAt, Timezone: now.Location().String(), Notifications: a.config.Notifications,
	})
}
