// Command api serves the Squelch REST API (contracts/openapi.yaml): sessions, config, feeds,
// stream grants, history, and the RevenueCat webhook with its reconcile cron.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/squelch/squelch/services/api/internal/app"
	"github.com/squelch/squelch/services/api/internal/config"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	logLevel := flag.String("log-level", "info", "debug | info | warn | error")
	flag.Parse()
	if *showVersion {
		fmt.Println("api", version)
		return
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintln(os.Stderr, "api: bad -log-level:", err)
		os.Exit(2)
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})).With("component", "api")
	cfg, err := config.FromEnv()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := app.Run(ctx, cfg, log, version, nil); err != nil {
		log.Error("stopped with errors", "err", err)
		os.Exit(1)
	}
}
