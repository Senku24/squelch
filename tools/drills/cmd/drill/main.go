// Command drill runs launch-readiness drills against a running stack.
//
//	drill killswitch [--feed ID]   ACCEPTANCE L3: disable → URLs refused, playback ends ≤ 60 s → re-enable
//	drill legal                    ACCEPTANCE L1/L2/L4: no UK/IN feed can exist or go live; pending CA invisible
//
// Exit status: 0 pass, 1 drill failed, 2 usage or setup error.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/squelch/squelch/tools/drills/internal/drill"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: drill killswitch|legal [flags]  (see tools/drills/README.md)")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	apiURL := fs.String("api", env("SQUELCH_API_URL", "http://localhost:8080"), "API base URL")
	adminHeader := fs.String("admin-header", env("SQUELCH_ADMIN_HEADER", ""), "header for the admin credential (default Authorization: Bearer)")
	dbURL := fs.String("database-url", env("DATABASE_URL", ""), "Postgres URL for database checks (optional)")
	out := fs.String("out", ".drills", "directory for <drill>.json")
	feed := fs.String("feed", env("DRILL_FEED", "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b"), "killswitch: a live feed (default: dev seed SFO Tower)")
	storefront := fs.String("storefront", "US", "killswitch: storefront for the listener session")
	poll := fs.Duration("poll", time.Second, "killswitch: player poll interval")
	grace := fs.Duration("grace", 2*time.Second, "killswitch: max time for new URLs to be refused")
	deadline := fs.Duration("stop-deadline", 60*time.Second, "killswitch: playback must stop within")
	restoreWithin := fs.Duration("restore-within", 45*time.Second, "killswitch: playable again within (relay refreshes legal_status every 10 s)")
	noRestore := fs.Bool("no-restore", false, "killswitch: leave the feed disabled")
	reason := fs.String("reason", "kill-switch drill", "killswitch: kill_reason recorded with the disable")
	caFeed := fs.String("ca-feed", env("DRILL_CA_FEED", ""), "legal: a pending Canadian feed id to probe")
	allowCA := fs.Bool("allow-ca-live", false, "legal: Canada signed off; live CA feeds are allowed")
	_ = fs.Parse(os.Args[2:])

	admin := os.Getenv("SQUELCH_ADMIN_TOKEN")
	api := drill.NewAPI(*apiURL, admin, *adminHeader)
	var res *drill.Result
	switch os.Args[1] {
	case "killswitch":
		cfg := drill.KillswitchConfig{Feed: *feed, Storefront: *storefront, PollEvery: *poll, Grace: *grace,
			StopDeadline: *deadline, RestoreWithin: *restoreWithin, NoRestore: *noRestore, Reason: *reason}
		if *dbURL != "" {
			cfg.Audit = drill.AuditCounter(*dbURL)
		}
		res = drill.Killswitch(ctx, api, cfg)
	case "legal":
		res = drill.Legal(ctx, api, drill.LegalConfig{DatabaseURL: *dbURL, CAFeed: *caFeed, AllowCALive: *allowCA})
	default:
		fmt.Fprintf(os.Stderr, "unknown drill %q\n", os.Args[1])
		os.Exit(2)
	}
	fmt.Print(res.Text())
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err == nil {
			b, _ := json.MarshalIndent(res, "", "  ")
			_ = os.WriteFile(filepath.Join(*out, res.Drill+".json"), append(b, '\n'), 0o644)
		}
	}
	if !res.Pass {
		os.Exit(1)
	}
}
