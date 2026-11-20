// Package apps registers the compiled app catalogue. User-created instances
// are constructed from validated JSON and restored from SQLite by the runtime.
package apps

import (
	"appdgo"
	boilerautomation "appdgo/apps/bolier"
	"appdgo/apps/eventservice"
	"appdgo/apps/pirtimeroff"
	"appdgo/apps/simpletimeroff"
	"appdgo/apps/tunableplayground"
	"context"
)

func RegisterTypes(ctx context.Context, runtime *appdgo.Runtime) error {
	for _, definition := range []appdgo.AppType{simpletimeroff.Type(), eventservice.Type(), tunableplayground.Type(), pirtimeroff.Type(), boilerautomation.Type()} {
		if err := runtime.RegisterType(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}
