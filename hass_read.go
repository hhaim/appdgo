package appdgo

import (
	"appdgo/internal/hass"
	"appdgo/internal/model"
	"context"
	"fmt"
	"time"
)

// ReadHomeAssistant uses the applied settings and runs network I/O off G1.
func (r *Runtime) ReadHomeAssistant(ctx context.Context, query hass.ReadQuery) (any, error) {
	select {
	case r.hassReads <- struct{}{}:
		defer func() { <-r.hassReads }()
	default:
		return nil, ErrBusy
	}
	value, err := r.call(ctx, func() (any, error) {
		if r.settings.Revision == 0 {
			return nil, fmt.Errorf("%w: save Home Assistant settings first", ErrNotReady)
		}
		return r.settings, nil
	})
	if err != nil {
		return nil, err
	}
	queryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	return hass.Read(queryCtx, value.(model.Settings), query)
}
