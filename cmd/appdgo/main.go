package main

import (
	"appdgo"
	"appdgo/apps"
	"appdgo/internal/simprofile"
	"appdgo/internal/storage"
	"appdgo/internal/web"
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP listen address")
	db := flag.String("db", "", "SQLite file (default: data/appdgo.sqlite for real, data/appdgo-sim.sqlite for sim)")
	profile := flag.String("profile", "real", "startup profile: real or sim (use a separate database for each)")
	exportState := flag.String("export-state", "", "export all SQLite state to a new backup file and exit")
	importState := flag.String("import-state", "", "restore a backup to a new -db path and exit")
	backupDir := flag.String("backup-dir", os.Getenv("APPDGO_BACKUP_DIR"), "directory for automatic SQLite backups")
	timerFactor := flag.Float64("timer-factor", 1, "simulation-only app timer speed factor (10 makes 10 minutes 1 minute)")
	localContainer := flag.Bool("local-container", false, "allow an unauthenticated container listener with localhost-only published ports")
	flag.Parse()
	if *profile != "real" && *profile != "sim" {
		slog.Error("profile must be real or sim")
		os.Exit(1)
	}
	if *exportState != "" && *importState != "" {
		slog.Error("-export-state and -import-state are mutually exclusive")
		os.Exit(1)
	}
	if *importState != "" && *db == "" {
		slog.Error("-import-state requires an explicit -db path")
		os.Exit(1)
	}
	if *profile != "sim" && *timerFactor != 1 {
		slog.Error("-timer-factor requires -profile sim")
		os.Exit(1)
	}
	if *db == "" {
		*db = "data/appdgo.sqlite"
		if *profile == "sim" {
			*db = "data/appdgo-sim.sqlite"
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *exportState != "" {
		if err := storage.ExportState(ctx, *db, *exportState, *profile); err != nil {
			slog.Error("cannot export SQLite state", "error", err)
			os.Exit(1)
		}
		slog.Info("exported SQLite state", "file", *exportState)
		return
	}
	if *importState != "" {
		if err := storage.ImportState(ctx, *importState, *db, *profile); err != nil {
			slog.Error("cannot import SQLite state", "error", err)
			os.Exit(1)
		}
		slog.Info("imported SQLite state", "database", *db)
		return
	}
	password := os.Getenv("APPDGO_ADMIN_PASSWORD")
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		slog.Error("cannot listen", "error", err)
		os.Exit(1)
	}
	address := listener.Addr().(*net.TCPAddr)
	if !address.IP.IsLoopback() && password == "" && !*localContainer {
		listener.Close()
		slog.Error("set APPDGO_ADMIN_PASSWORD before listening outside loopback")
		os.Exit(1)
	}
	runtime, err := appdgo.NewWithBackup(*db, *backupDir, *profile)
	if err != nil {
		listener.Close()
		slog.Error("cannot open runtime database", "error", err)
		os.Exit(1)
	}
	go runtime.Run(ctx)
	if err := runtime.SetSimulationTimerFactor(ctx, *timerFactor); err != nil {
		listener.Close()
		stop()
		<-runtime.Done()
		slog.Error("invalid simulation timer factor", "error", err)
		os.Exit(1)
	}
	if *timerFactor != 1 {
		slog.Info("simulation app timers scaled", "factor", *timerFactor)
	}
	if err := apps.RegisterTypes(ctx, runtime); err != nil {
		listener.Close()
		stop()
		<-runtime.Done()
		slog.Error("cannot register app types", "error", err)
		return
	}
	if *profile == "sim" {
		url := envOr("APPDGO_SIM_HASS_URL", "http://127.0.0.1:8123")
		token := os.Getenv("HASS_SIM_TOKEN")
		if token == "" {
			listener.Close()
			stop()
			<-runtime.Done()
			slog.Error("set HASS_SIM_TOKEN before starting the sim profile")
			os.Exit(1)
		}
		setup, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := simprofile.Bootstrap(setup, runtime, url, token, envOr("APPDGO_SIM_TIMEZONE", "Asia/Jerusalem"))
		cancel()
		if err != nil {
			listener.Close()
			stop()
			<-runtime.Done()
			slog.Error("cannot prepare simulation profile", "error", err)
			os.Exit(1)
		}
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	if *localContainer {
		port = ""
	} // Host-side mapped port can differ from the container port.
	server := &http.Server{Handler: (&web.Server{Runtime: runtime, DatabasePath: *db, AdminPassword: password, ListenPort: port, Profile: *profile, SimulatorURL: envOr("APPDGO_SIM_UI_URL", "http://127.0.0.1:8124")}).Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
	}()
	slog.Info("AppDGo listening", "address", listener.Addr().String(), "profile", *profile)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("HTTP server failed", "error", err)
		stop()
	}
	stop()
	<-runtime.Done()
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
