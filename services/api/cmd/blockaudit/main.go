// Command blockaudit reports any blocked aircraft (blocked_aircraft by icao24 or registration)
// still present in stored positions, the 1-minute downsample, attributions, events, search
// results, Redis keys or (with -api) a running API. Exit status: 0 clean, 1 findings,
// 2 the audit could not run. -fix deletes or unlinks what the database still holds first.
//
//	DATABASE_URL=... blockaudit [-api http://localhost:8080 -token $TOKEN] [-redis] [-json] [-fix]
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/squelch/squelch/services/api/internal/blockaudit"
	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/store"
)

func main() {
	api := flag.String("api", "", "running API base URL to check (optional)")
	token := flag.String("token", os.Getenv("BLOCKAUDIT_API_TOKEN"), "bearer token for -api (default $BLOCKAUDIT_API_TOKEN)")
	useRedis := flag.Bool("redis", true, "scan Redis keys when REDIS_URL is set")
	asJSON := flag.Bool("json", false, "print the report as JSON")
	fix := flag.Bool("fix", false, "delete blocked positions and unlink attributions/events before auditing")
	flag.Parse()

	cfg, err := config.LoadJob(os.Getenv)
	if err != nil {
		fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fail(err)
	}
	defer st.Close()
	if *fix {
		n, err := blockaudit.Fix(ctx, st)
		if err != nil {
			fail(err)
		}
		fmt.Fprintf(os.Stderr, "blockaudit: fixed %v\n", n)
	}
	opts := blockaudit.Options{APIURL: *api, APIToken: *token}
	if *useRedis && cfg.RedisURL != "" {
		ro, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			fail(err)
		}
		rdb := redis.NewClient(ro)
		defer func() { _ = rdb.Close() }()
		opts.Redis = rdb
	}
	rep, err := blockaudit.Run(ctx, st, opts)
	if err != nil {
		fail(err)
	}
	if *asJSON {
		_ = json.NewEncoder(os.Stdout).Encode(rep)
	} else {
		fmt.Printf("blocked aircraft: %d, findings: %d\n", rep.Blocked, len(rep.Findings))
		for _, f := range rep.Findings {
			fmt.Printf("  %-22s %-6s %s\n", f.Where, f.Icao24, f.Detail)
		}
	}
	if len(rep.Findings) > 0 {
		os.Exit(1)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "blockaudit:", err)
	os.Exit(2)
}
