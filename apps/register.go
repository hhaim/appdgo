// Package apps registers the compiled app catalogue. User-created instances
// are constructed from validated JSON and restored from SQLite by the runtime.
package apps

import (
	"appdgo"
	"appdgo/apps/alarm"
	"appdgo/apps/basebuttonlistener"
	"appdgo/apps/binarystateactions"
	"appdgo/apps/boilermonitor"
	boilerautomation "appdgo/apps/bolier"
	"appdgo/apps/cwbirrigation"
	"appdgo/apps/eventaction"
	"appdgo/apps/eventservice"
	"appdgo/apps/gatewayringtone"
	"appdgo/apps/generalmonitornotification"
	"appdgo/apps/heatapp"
	"appdgo/apps/heatindex"
	"appdgo/apps/humidityswitch"
	"appdgo/apps/inverteracapp"
	"appdgo/apps/lightapp"
	"appdgo/apps/outdoorlampwithpir"
	"appdgo/apps/pirtimeroff"
	"appdgo/apps/shabbatnotice"
	"appdgo/apps/shutterautooff"
	"appdgo/apps/simpletimeroff"
	"appdgo/apps/simpletimeroffv2"
	"appdgo/apps/solaredgemonitor"
	"appdgo/apps/tunableplayground"
	"appdgo/apps/watermonitor"
	"context"
)

func RegisterTypes(ctx context.Context, runtime *appdgo.Runtime) error {
	for _, definition := range []appdgo.AppType{simpletimeroff.Type(), simpletimeroffv2.Type(), eventservice.Type(), eventaction.Type(), binarystateactions.Type(), gatewayringtone.Type(), tunableplayground.Type(), pirtimeroff.Type(), outdoorlampwithpir.Type(), boilerautomation.Type(), boilermonitor.Type(), cwbirrigation.Type(), watermonitor.Type(), heatapp.Type(), heatindex.Type(), humidityswitch.Type(), inverteracapp.Type(), shabbatnotice.Type(), shutterautooff.Type(), basebuttonlistener.Type(), lightapp.Type(), alarm.Type(), solaredgemonitor.Type(), generalmonitornotification.Type()} {
		if err := runtime.RegisterType(ctx, definition); err != nil {
			return err
		}
	}
	return nil
}
