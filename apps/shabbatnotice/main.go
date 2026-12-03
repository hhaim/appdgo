// Package shabbatnotice sends transition notices from the retained Hebcal state.
package shabbatnotice

import "appdgo"

type app struct{}

func (a *app) initialize(c *appdgo.AppContext) error {
	if err := c.AddCount("started_notices_total", "Shabbat start notifications requested."); err != nil {
		return err
	}
	if err := c.AddCount("ended_notices_total", "Shabbat end notifications requested."); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{
		Entity: appdgo.HebcalEntity, Old: "off", New: "on", UsableOnly: true,
	}, a.started); err != nil {
		return err
	}
	if _, err := c.ListenState(appdgo.StateSpec{
		Entity: appdgo.HebcalEntity, Old: "on", New: "off", UsableOnly: true,
	}, a.ended); err != nil {
		return err
	}
	c.Log("Shabbat notices initialized from %s; no startup notice sent", appdgo.HebcalEntity)
	return nil
}

func (a *app) started(c *appdgo.AppContext, _ appdgo.StateChange) {
	a.notifyTransition(c, "Shabbat is on", "started_notices_total")
}

func (a *app) ended(c *appdgo.AppContext, _ appdgo.StateChange) {
	a.notifyTransition(c, "Shabbat is off", "ended_notices_total")
}

func (a *app) notifyTransition(c *appdgo.AppContext, message, counter string) {
	if _, err := c.HANotify(message); err != nil {
		return
	}
	if err := c.Inc(counter, 1); err != nil {
		c.LogError("cannot increment Hebcal notification counter", err)
	}
	c.Log("Hebcal transition notification requested: %s", message)
}
