// Command contentload validates and upserts the repository content: Learn ATC lessons
// (content/lessons/*.yaml), stamp definitions (content/stamps.yaml) and the airline
// telephony directory (data/telephony.csv). -check validates without writing (CI).
//
//	contentload [-content ../../content] [-telephony ../../data/telephony.csv] [-check]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/squelch/squelch/services/api/internal/config"
	"github.com/squelch/squelch/services/api/internal/content"
	"github.com/squelch/squelch/services/api/internal/store"
)

func main() {
	dir := flag.String("content", envOr("CONTENT_DIR", "../../content"), "content directory (lessons/, stamps.yaml)")
	tel := flag.String("telephony", envOr("TELEPHONY_CSV", "../../data/telephony.csv"), "airline telephony CSV (empty: skip)")
	check := flag.Bool("check", false, "validate only; do not touch the database")
	flag.Parse()
	set, err := content.Read(*dir, *tel)
	if err != nil {
		fail(err)
	}
	fmt.Printf("content ok: %d lessons, %d stamps, %d airlines\n", len(set.Lessons), len(set.Stamps), len(set.Airlines))
	if *check {
		return
	}
	cfg, err := config.LoadJob(os.Getenv)
	if err != nil {
		fail(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fail(err)
	}
	defer st.Close()
	res, err := content.Apply(ctx, st.Pool, set)
	if err != nil {
		fail(err)
	}
	fmt.Printf("written: %d lessons, %d stamps, %d airlines\n", res.Lessons, res.Stamps, res.Airlines)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "contentload:", err)
	os.Exit(1)
}
