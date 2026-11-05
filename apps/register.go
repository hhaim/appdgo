// Package apps registers the compiled app catalogue. User-created instances
// are constructed from validated JSON and restored from SQLite by the runtime.
package apps

import (
	"appdgo"
	"appdgo/apps/eventservice"
	"appdgo/apps/simpletimeroff"
	"context"
)

func RegisterTypes(ctx context.Context, runtime *appdgo.Runtime) error {
	for _, definition := range []appdgo.AppType{simpletimeroff.Type(), eventservice.Type()} {
		if err := runtime.RegisterType(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}
