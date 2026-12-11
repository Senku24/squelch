// Command retention runs the retention job once (BACKEND §5): transmission audio past
// AUDIO_RETENTION, expired clips, a check of the TimescaleDB position policies, and orphaned
// objects. The API runs the same job daily when RETENTION_ENABLED; this command is for cron
// deployments and backfills. Exit status: 0 done or skipped (not due / another run holds the
// lock), 1 a step failed, 2 bad configuration.
//
//	retention [-force] [-full]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/squelch/squelch/services/api/internal/app"
	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/objstore"
	"github.com/squelch/squelch/services/api/internal/retention"
	"github.com/squelch/squelch/services/api/internal/store"
)

func main() {
	force := flag.Bool("force", false, "run even if the last run is within RETENTION_EVERY")
	full := flag.Bool("full", false, "sweep every audio object for orphans, not just recent days")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("component", "retention")
	cfg, err := config.LoadJob(os.Getenv)
	if err == nil && (cfg.S3Endpoint == "" || cfg.S3Bucket == "") {
		err = errors.New("S3_ENDPOINT and S3_BUCKET are required")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "retention:", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("db", "err", err)
		os.Exit(1)
	}
	defer st.Close()
	obj, err := objstore.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region)
	if err != nil {
		log.Error("s3", "err", err)
		os.Exit(2)
	}
	rc := app.RetentionConfig(cfg)
	rc.FullOrphanScan = *full
	rep, ran, err := retention.New(st.Pool, obj, rc, log).RunIfDue(ctx, *force)
	if !ran && err == nil {
		log.Info("skipped: not due or another run holds the lock")
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(rep)
	if err != nil {
		log.Error("run", "err", err)
		os.Exit(1)
	}
}
