package pirtimeroff

import (
	"appdgo"
	"slices"
)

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
	VerifyingEntity   string                 `json:"verifying_entity,omitempty"`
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
	target := a.outputs[a.shutdownIndex]
	status := Status{
		Config: a.config, Phase: string(a.phase), Activity: a.activity,
		Shabbat: shabbat, ShabbatKnown: calendarErr == nil, PIRPermitted: a.pirPermitted(c),
		Attempts: target.verification.Attempts(), LastError: a.lastError,
		States: []appdgo.StateSnapshot{},
	}
	if timer, err := target.verification.Info(c); err == nil {
		status.VerificationTimer = &timer
		status.VerifyingEntity = target.entity
	} else if timer, err := a.timer.Info(c); err == nil {
		status.Timer = &timer
	}
	status.Retries = max(0, status.Attempts-1)
	for _, entity := range slices.Concat(a.config.outputEntities(), []string{appdgo.HebcalEntity}, a.config.PIREntities) {
		if state, err := c.GetState(entity); err == nil {
			status.States = append(status.States, state)
		}
	}
	return appdgo.JSONResponse(200, status)
}
