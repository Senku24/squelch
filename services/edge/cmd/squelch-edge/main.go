// Command squelch-edge runs on a receiver box: it squelches and encodes each airband channel,
// keeps a 72 h ring buffer, streams carriers to ingest over mTLS and backfills after outages.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/squelch/squelch/services/edge/internal/config"
	"github.com/squelch/squelch/services/edge/internal/daemon"
	"github.com/squelch/squelch/services/edge/internal/opus"
)

// version is set at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	cfgPath := flag.String("config", "/etc/squelch-edge/edge.yaml", "config file")
	showVersion := flag.Bool("version", false, "print the version and exit")
	check := flag.Bool("check", false, "validate the config and exit")
	logLevel := flag.String("log-level", "info", "debug | info | warn | error")
	flag.Parse()

	if *showVersion {
		fmt.Printf("squelch-edge %s (%s)\n", version, opus.Version())
		return
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintln(os.Stderr, "squelch-edge: bad -log-level:", err)
		os.Exit(2)
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("config", "component", "edge", "path", *cfgPath, "err", err)
		os.Exit(2)
	}
	if *check {
		fmt.Printf("%s: ok (%d feeds)\n", *cfgPath, len(cfg.Feeds))
		return
	}

	d, err := daemon.New(cfg, log, version)
	if err != nil {
		log.Error("start", "component", "edge", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := d.Run(ctx); err != nil {
		log.Error("stopped with errors", "component", "edge", "err", err)
		os.Exit(1)
	}
}
