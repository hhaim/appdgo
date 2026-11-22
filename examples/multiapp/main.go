// This host shares one runtime and UI between two separately packaged apps.
// Configure HA in the UI before the apps initialize. Flags select the devices.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"appdgo"
	"appdgo/apps"
	"appdgo/apps/eventservice"
	"appdgo/apps/simpletimeroff"
	"appdgo/internal/web"
)

func main() {
	db := flag.String("db", "data/multiapp.sqlite", "SQLite settings file")
	input := flag.String("start", "input_boolean.start", "timer app start input")
	minutes := flag.String("minutes", "input_number.minutes", "timer app duration input")
	switchID := flag.String("switch", "switch.desk", "entity both apps can control")
	at := flag.String("at", "", "optional daily HH:MM[:SS] for the event-service app")
	flag.Parse()
	runtime, err := appdgo.New(*db)
	if err != nil {
		slog.Error("cannot open runtime", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go runtime.Run(ctx)
	if err := apps.RegisterTypes(ctx, runtime); err != nil {
		stop()
		<-runtime.Done()
		slog.Error("cannot register app types", "error", err)
		return
	}
	for _, spec := range []appdgo.AppSpec{
		simpletimeroff.New("timer-off", simpletimeroff.Config{InputStart: *input, InputTime: *minutes, Switches: []string{*switchID}}),
		eventservice.New("event-service", eventservice.Config{EventType: "appdgo_activate", At: *at, EntityID: *switchID, Domain: "homeassistant", Service: "turn_on"}),
	} {
		if err := runtime.RegisterApp(ctx, spec); err != nil {
			slog.Error("cannot register app", "id", spec.ID, "error", err)
			stop()
			<-runtime.Done()
			return
		}
	}
	server := &http.Server{Addr: "127.0.0.1:8080", Handler: (&web.Server{Runtime: runtime, DatabasePath: *db, AdminPassword: os.Getenv("APPDGO_ADMIN_PASSWORD"), ListenPort: "8080"}).Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	slog.Info("multi-app example listening", "address", server.Addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("HTTP server failed", "error", err)
	}
	stop()
	<-runtime.Done()
}
