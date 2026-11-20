package pirtimeroff

import "appdgo"

type Status struct {
	Config            Config                 `json:"config"`
	Phase             string                 `json:"phase"`
	Activity          bool                   `json:"activity"`
	Shabbat           bool                   `json:"shabbat"`
	ShabbatKnown      bool                   `json:"shabbat_known"`
	PIRPermitted      bool                   `json:"pir_permitted"`
	Retries           int                    `json:"retries"`
	Attempts          int                    `json:"attempts"`
	LastError         string                 `json:"last_error,omitempty"`
	Timer             *appdgo.TimerInfo      `json:"timer"`
	VerificationTimer *appdgo.TimerInfo      `json:"verification_timer"`
	States            []appdgo.StateSnapshot `json:"states"`
}

func (a *app) handleHTTP(c *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
	if request.Path != "status" {
		return appdgo.AppResponse{}, appdgo.ErrNotFound
	}
	if request.Method != "GET" {
		return appdgo.JSONResponse(405, map[string]string{"error": "use GET"})
	}
	shabbat, calendarErr := c.IsSaturday()
	status := Status{
		Config: a.config, Phase: a.phase, Activity: a.activity,
		Shabbat: shabbat, ShabbatKnown: calendarErr == nil, PIRPermitted: a.pirPermitted(c),
		Retries: a.retries, Attempts: a.attempts, LastError: a.lastError,
		States: []appdgo.StateSnapshot{},
	}
	if a.timer != "" {
		if timer, err := c.InfoTimer(a.timer); err == nil {
			if a.phase == "verifying_off" {
				status.VerificationTimer = &timer
			} else {
				status.Timer = &timer
			}
		}
	}
	for _, entity := range append([]string{a.config.Entity, appdgo.HebcalEntity}, a.config.PIREntities...) {
		if state, err := c.GetState(entity); err == nil {
			status.States = append(status.States, state)
		}
	}
	return appdgo.JSONResponse(200, status)
}
