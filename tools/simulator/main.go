// Command simulator is a fake receiver for local development and tests. It replays scenario
// files (synthetic TTS speech + ADS-B tracks + injected faults) over the edge protocol, serves
// the same scenarios as raw radio input for the edge daemon, and includes a reference ingest
// sink. No radio hardware is needed. See tools/simulator/README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/squelch/squelch/packages/edgekit/devpki"
	"github.com/squelch/squelch/packages/edgekit/proto"
	"github.com/squelch/squelch/packages/edgekit/sink"
	"github.com/squelch/squelch/tools/simulator/internal/edgesim"
	"github.com/squelch/squelch/tools/simulator/internal/render"
	"github.com/squelch/squelch/tools/simulator/internal/scenario"
)

const usage = `usage: simulator <command> [flags] [scenario.yaml ...]

commands:
  e2e       play scenarios against an in-process reference sink and verify them (make e2e)
  run       play one scenario to an ingest endpoint over the edge protocol
  raw       serve one scenario as raw PCM per feed + readsb JSON (input for the edge daemon)
  sink      run the reference cloud endpoint of the edge protocol
  render    render scenario audio into the cache and print timings
  validate  check scenario files without rendering
  certs     write the deterministic dev PKI and print receiver fingerprints

Scenarios default to scenarios/*.yaml. Run "simulator <command> -h" for flags.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "e2e":
		err = cmdE2E(ctx, os.Args[2:])
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "raw":
		err = cmdRaw(ctx, os.Args[2:])
	case "sink":
		err = cmdSink(ctx, os.Args[2:])
	case "render":
		err = cmdRender(ctx, os.Args[2:])
	case "validate":
		err = cmdValidate(os.Args[2:])
	case "certs":
		err = cmdCerts(os.Args[2:])
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "simulator:", err)
		os.Exit(1)
	}
}

func defaultCache() string {
	if d := os.Getenv("SQUELCH_SIM_CACHE"); d != "" {
		return d
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "squelch-simulator", "audio")
	}
	return filepath.Join(os.TempDir(), "squelch-simulator", "audio")
}

type common struct {
	tts     *string
	cache   *string
	verbose *bool
}

func addCommon(fs *flag.FlagSet) common {
	return common{
		tts:     fs.String("tts", envOr("SQUELCH_SIM_TTS", "auto"), "speech engine: auto | say | espeak-ng | synth"),
		cache:   fs.String("cache", defaultCache(), "rendered audio cache directory"),
		verbose: fs.Bool("v", false, "log protocol activity"),
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func (c common) renderer() (*render.Renderer, error) { return render.New(*c.tts, *c.cache) }

func (c common) logf() func(string, ...any) {
	if *c.verbose {
		return func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }
	}
	return func(string, ...any) {}
}

func scenarioPaths(args []string) ([]string, error) {
	if len(args) > 0 {
		return args, nil
	}
	paths, err := filepath.Glob("scenarios/*.yaml")
	if err != nil || len(paths) == 0 {
		return nil, fmt.Errorf("no scenarios given and none found in scenarios/")
	}
	sort.Strings(paths)
	return paths, nil
}

func cmdE2E(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("e2e", flag.ExitOnError)
	c := addCommon(fs)
	speed := fs.Float64("speed", 10, "time compression (scenario seconds per wall second)")
	enc := fs.String("enc", "cbor", "frame encoding: cbor | json")
	reportDir := fs.String("report-dir", "", "write one JSON report per scenario here")
	_ = fs.Parse(args)
	paths, err := scenarioPaths(fs.Args())
	if err != nil {
		return err
	}
	e, err := proto.ParseEncoding(*enc)
	if err != nil {
		return err
	}
	r, err := c.renderer()
	if err != nil {
		return err
	}
	fmt.Printf("rendering %d scenarios with %s (cache %s)...\n", len(paths), r.Engine.Name(), r.CacheDir)
	return runE2E(ctx, paths, r, *speed, e, *reportDir, c.logf())
}

func cmdRun(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	c := addCommon(fs)
	target := fs.String("target", envOr("SQUELCH_INGEST_URL", "wss://localhost:7443/v1/edge"), "ingest edge endpoint")
	enc := fs.String("enc", "cbor", "frame encoding: cbor | json")
	speed := fs.Float64("speed", 1, "time compression; keep 1 against real ingest")
	loop := fs.Bool("loop", false, "repeat the scenario forever")
	truth := fs.String("truth", "", "append ground-truth JSON lines (speaker, aircraft, text per transmission) to this file")
	beepEvery := fs.Duration("beep-every", 0, "latency harness: key a coded beep every interval on --beep-feed (0 = off)")
	beepFeed := fs.String("beep-feed", "", "latency harness: feed id or label for beeps (default: the first feed)")
	beepLog := fs.String("beep-log", "", "latency harness: append one JSON line per beep (index, frequency, air time) to this file")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("run takes exactly one scenario file")
	}
	if *beepEvery < 0 || (*beepEvery > 0 && *beepEvery < time.Second) {
		return fmt.Errorf("--beep-every must be 0 (off) or at least 1s")
	}
	e, err := proto.ParseEncoding(*enc)
	if err != nil {
		return err
	}
	r, err := c.renderer()
	if err != nil {
		return err
	}
	p, err := prepare(ctx, fs.Arg(0), r)
	if err != nil {
		return err
	}
	for _, w := range p.TL.Warnings {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	opt := edgesim.Options{URL: *target, Encoding: e, Speed: *speed, Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }}
	if *loop {
		opt.Loops = -1
	}
	if *truth != "" {
		f, err := os.OpenFile(*truth, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		opt.Truth = f
	}
	if *beepEvery > 0 {
		b, closeLog, err := beepConfig(ctx, r, p.S, *beepEvery, *beepFeed, *beepLog)
		if err != nil {
			return err
		}
		defer closeLog()
		opt.Beeps = b
		fmt.Fprintf(os.Stderr, "simulator: beeps every %s on feed %s, log %q\n", *beepEvery, b.FeedID, *beepLog)
	}
	fmt.Fprintf(os.Stderr, "simulator: %s as %s -> %s (%.0fs, speed %.0fx)\n", p.S.Name, p.S.Receiver, *target, p.S.DurationS, *speed)
	st, err := edgesim.Run(ctx, p.S, p.TL, opt)
	fmt.Fprintf(os.Stderr, "simulator: sessions=%d frames=%v buffered=%v backfills=%d beeps=%d\n", st.Sessions, st.LiveFrames, st.BufferedFrames, st.BackfillUploads, st.Beeps)
	return err
}

// Beep tone parameters (contracts/relay.md §5 harness): about 300 ms at -12 dBFS.
const (
	beepSeconds = 0.3
	beepDBFS    = -12
)

// beepFeed resolves --beep-feed: a feed id or label; empty means the first feed.
func beepFeed(s *scenario.Scenario, idOrLabel string) (scenario.Feed, error) {
	if idOrLabel == "" {
		return s.Feeds[0], nil
	}
	for _, f := range s.Feeds {
		if f.ID == idOrLabel {
			return f, nil
		}
	}
	if f, ok := s.FeedByLabel(idOrLabel); ok {
		return f, nil
	}
	return scenario.Feed{}, fmt.Errorf("--beep-feed %q: no feed with that id or label in %s", idOrLabel, s.Name)
}

// beepConfig renders the beep tones and opens the beep log.
func beepConfig(ctx context.Context, r *render.Renderer, s *scenario.Scenario, every time.Duration, feedRef, logPath string) (*edgesim.Beeps, func(), error) {
	feed, err := beepFeed(s, feedRef)
	if err != nil {
		return nil, nil, err
	}
	b := &edgesim.Beeps{Every: every, FeedID: feed.ID}
	for c := range edgesim.BeepClasses {
		a, err := r.Beep(ctx, edgesim.BeepHz(c), beepSeconds, beepDBFS)
		if err != nil {
			return nil, nil, fmt.Errorf("render beep: %w", err)
		}
		b.Packets[c] = a.Packets
	}
	closeLog := func() {}
	if logPath != "" {
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, nil, err
		}
		b.Log = f
		closeLog = func() { _ = f.Close() }
	}
	return b, closeLog, nil
}

func cmdRaw(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("raw", flag.ExitOnError)
	c := addCommon(fs)
	pcm := fs.String("pcm", "127.0.0.1:7600", "first PCM port; feed i listens on port+i (port 0: each feed picks a free port, logged)")
	adsb := fs.String("adsb", "127.0.0.1:8080", "readsb JSON address (empty to disable)")
	stdout := fs.String("stdout", "", "write this feed's PCM to stdout instead of TCP (feed label)")
	speed := fs.Float64("speed", 1, "time compression")
	loop := fs.Bool("loop", false, "repeat forever")
	wait := fs.Bool("wait-clients", false, "start the scenario clock once every feed has a PCM client")
	truth := fs.String("truth", "", "write ground truth JSON lines (clock start + scenario offset, i.e. sample-count time) to this file")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("raw takes exactly one scenario file")
	}
	r, err := c.renderer()
	if err != nil {
		return err
	}
	p, err := prepare(ctx, fs.Arg(0), r)
	if err != nil {
		return err
	}
	logf := func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }
	o := rawOptions{PCMAddr: *pcm, ADSBAddr: *adsb, StdoutFeed: *stdout, Out: os.Stdout, Speed: *speed, Loop: *loop, WaitClients: *wait, Logf: logf}
	if *truth != "" {
		f, err := os.Create(*truth)
		if err != nil {
			return err
		}
		defer f.Close()
		o.Truth = f
	}
	return runRaw(ctx, p, o)
}

func cmdSink(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sink", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:7443", "listen address")
	strict := fs.Bool("strict", true, "only accept the dev receiver certificates")
	_ = fs.Parse(args)
	cfg := sink.Config{Addr: *listen, Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }}
	if *strict {
		cfg.AllowedFingerprints = allowedFingerprints()
	}
	srv, err := sink.Start(cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "sink: edge endpoint %s (report: https://%s/report)\n", srv.URL(), srv.Addr())
	<-ctx.Done()
	return srv.Close()
}

func cmdRender(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("render", flag.ExitOnError)
	c := addCommon(fs)
	_ = fs.Parse(args)
	paths, err := scenarioPaths(fs.Args())
	if err != nil {
		return err
	}
	r, err := c.renderer()
	if err != nil {
		return err
	}
	for _, path := range paths {
		p, err := prepare(ctx, path, r)
		if err != nil {
			return err
		}
		var speech int64
		for _, a := range p.Audio {
			speech += a.DurationMs()
		}
		fmt.Printf("%-28s %3d calls  %5.1fs of speech  %4.0fs scenario  engine=%s\n", p.S.Name, len(p.Audio), float64(speech)/1000, p.S.DurationS, r.Engine.Name())
		for _, w := range p.TL.Warnings {
			fmt.Println("   warning:", w)
		}
	}
	return nil
}

func cmdValidate(args []string) error {
	paths, err := scenarioPaths(args)
	if err != nil {
		return err
	}
	var failed []string
	for _, p := range paths {
		if _, err := scenario.Load(p); err != nil {
			fmt.Println(err)
			failed = append(failed, p)
			continue
		}
		fmt.Println("ok  ", p)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d invalid: %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

func cmdCerts(args []string) error {
	fs := flag.NewFlagSet("certs", flag.ExitOnError)
	out := fs.String("out", "certs", "output directory")
	sql := fs.Bool("sql", false, "print UPDATE statements for the receiver table")
	_ = fs.Parse(args)
	fps, err := devpki.WriteAll(*out)
	if err != nil {
		return err
	}
	sites := make([]string, 0, len(fps))
	for s := range fps {
		sites = append(sites, s)
	}
	sort.Strings(sites)
	fmt.Fprintf(os.Stderr, "wrote DEV-ONLY edge PKI to %s (ca.crt, server.*, <site>.*)\n", *out)
	for _, s := range sites {
		if *sql {
			fmt.Printf("UPDATE receiver SET cert_fingerprint = '%s' WHERE id = '%s';\n", fps[s], devpki.Receivers[s])
		} else {
			fmt.Printf("%-12s %s  %s\n", s, devpki.Receivers[s], fps[s])
		}
	}
	return nil
}
