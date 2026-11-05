package main

import (
	"appdgo/internal/hasssim"
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8123", "HTTP listen address (publish container port on localhost only)")
	data := flag.String("data", "data/sim-home.json", "persistent simulated home JSON file")
	appURL := flag.String("appdgo-url", "http://127.0.0.1:8081", "browser URL for the AppDGo simulation UI")
	flag.Parse()
	token := os.Getenv("HASS_SIM_TOKEN")
	if token == "" {
		slog.Error("set HASS_SIM_TOKEN before starting the simulator")
		os.Exit(1)
	}
	sim, err := hasssim.New(*data, token)
	if err != nil {
		slog.Error("cannot load simulator", "error", err)
		os.Exit(1)
	}
	sim.AppDGoURL = *appURL
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: *listen, Handler: sim.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		sim.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	slog.Info("HASS simulator listening", "address", *listen)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("simulator failed", "error", err)
		os.Exit(1)
	}
}
