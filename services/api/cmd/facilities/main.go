// Command facilities loads data/facilities/*.json into facility.geometry_geojson (matched by
// kind + ident). Dev and staging use it after `make migrate`; production geometry comes from
// the NASR / Nav Canada loaders in the same format.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/squelch/squelch/services/api/internal/follow"
)

func main() {
	dir := flag.String("dir", "data/facilities", "directory of facility JSON files")
	dry := flag.Bool("dry-run", false, "validate only")
	flag.Parse()
	files, err := follow.ReadFacilityFiles(*dir)
	if err != nil {
		fail(err)
	}
	if *dry {
		fmt.Printf("%d facility files valid\n", len(files))
		return
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		fail(fmt.Errorf("DATABASE_URL is required"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		fail(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	updated := 0
	for _, f := range files {
		tag, err := conn.Exec(ctx, `UPDATE facility SET geometry_geojson = $3::jsonb WHERE kind = $1::facility_kind AND ident = $2`, f.Kind, f.Ident, string(f.Geometry))
		if err != nil {
			fail(fmt.Errorf("%s: %w", f.Path, err))
		}
		if tag.RowsAffected() == 0 {
			fmt.Fprintf(os.Stderr, "skip %s %s: no such facility\n", f.Kind, f.Ident)
			continue
		}
		updated++
	}
	fmt.Printf("updated %d of %d facilities\n", updated, len(files))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "facilities:", err)
	os.Exit(1)
}
