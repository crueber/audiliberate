// Command audiliberate is the headless pipeline and DB maintenance tool.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/mp4"
	"audiliberate/internal/pipeline"
	"audiliberate/internal/schedule"
	"audiliberate/internal/store"
)

// These are stamped by scripts/packaging/build-cli.sh and .github/workflows/build.yml through
// -ldflags "-X main.version=...". A plain `go build` reports the defaults.
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version", "-version", "--version":
		fmt.Printf("audiliberate %s (commit %s, built %s)\n", version, commit, date)
	case "run":
		runCmd(os.Args[2:])
	case "download":
		stageCmd("download", os.Args[2:])
	case "convert":
		stageCmd("convert", os.Args[2:])
	case "move":
		stageCmd("move", os.Args[2:])
	case "daemon":
		daemonCmd(os.Args[2:])
	case "list":
		listCmd(os.Args[2:])
	case "verify":
		verifyCmd(os.Args[2:])
	case "sync":
		syncCmd(os.Args[2:])
	case "reconcile":
		reconcileCmd(os.Args[2:])
	case "auth":
		authCmd(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: audiliberate <download|convert|move|run|daemon|list|verify|sync|reconcile|auth|version> [flags]")
	fmt.Fprintln(os.Stderr, "  auth import -auth audible.json [-marketplace us]")
	fmt.Fprintln(os.Stderr, "  sync [-full]")
	fmt.Fprintln(os.Stderr, "  reconcile -library ~/Audiobooks")
	fmt.Fprintln(os.Stderr, "  download -asin <asin[,asin]> [-work dir] [-prefer best|aaxc|aax]")
	fmt.Fprintln(os.Stderr, "  convert -asin <asin[,asin]> [-work dir]")
	fmt.Fprintln(os.Stderr, "  move -asin <asin[,asin]> [-dest ~/Audiobooks] [-naming ...] [-keep-source]")
	fmt.Fprintln(os.Stderr, "  run -asin <asin[,asin]> | -all [-since YYYY-MM-DD] [-dry-run]")
	fmt.Fprintln(os.Stderr, "  daemon [-schedule 03:30] [-interval 24h] [-once] [-no-sync]")
	fmt.Fprintln(os.Stderr, "  list [-parts] [-limit N]")
	fmt.Fprintln(os.Stderr, "  verify -file book.m4b")
}

func defaultDB() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "audiliberate", "audiliberate.db")
}

func openDB(path string) *store.Store {
	st, err := store.Open(path)
	if err != nil {
		fatal(err)
	}
	return st
}

func authClient(st *store.Store) (*audible.Auth, *audible.Client) {
	auth, err := st.Auth()
	if err != nil {
		fatal(fmt.Errorf("no auth in database; run: audiliberate auth import -auth audible.json (%w)", err))
	}
	return auth, audible.New(auth)
}

func stageCmd(stage string, args []string) {
	cfg := pipeline.DefaultConfig()
	fs := flag.NewFlagSet(stage, flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	fs.StringVar(&cfg.WorkDir, "work", cfg.WorkDir, "staging dir")
	dest := fs.String("dest", cfg.LibraryDir, "destination library dir (for move)")
	fs.StringVar(&cfg.Prefer, "prefer", cfg.Prefer, "best | aaxc | aax")
	fs.StringVar(&cfg.Naming, "naming", "", "output template (default {author}/{title}/{title}.m4b)")
	asinFlag := fs.String("asin", "", "comma-separated ASIN(s)")
	overwrite := fs.Bool("overwrite", false, "re-download / overwrite existing files")
	keepSource := fs.Bool("keep-source", false, "keep staging files after move")
	fs.Parse(args)

	var asins []string
	for _, a := range strings.Split(*asinFlag, ",") {
		if a = strings.TrimSpace(a); a != "" {
			asins = append(asins, a)
		}
	}
	if len(asins) == 0 {
		fmt.Fprintln(os.Stderr, "error: -asin is required")
		os.Exit(2)
	}
	cfg.LibraryDir = *dest
	cfg.Overwrite = *overwrite
	cfg.KeepSource = *keepSource
	cfg.LocalOnly = stage != "download"

	st := openDB(*db)
	defer st.Close()
	cfg.Store = st

	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()

	p, err := pipeline.New(cfg)
	if err != nil {
		fatal(err)
	}
	var results []pipeline.BookResult
	switch stage {
	case "download":
		results, err = p.Download(ctx, asins, pipeline.StageOptions{})
	case "convert":
		results, err = p.Convert(ctx, asins, pipeline.StageOptions{})
	case "move":
		results, err = p.Move(ctx, asins, *dest, pipeline.StageOptions{})
	}
	if err != nil {
		fatal(err)
	}
	var done, skipped, failed int
	for _, r := range results {
		switch r.Status {
		case pipeline.StatusDone:
			done++
		case pipeline.StatusSkipped:
			skipped++
		case pipeline.StatusFailed:
			failed++
			fmt.Fprintf(os.Stderr, "%s failed: %s\n", r.ASIN, r.Error)
		}
	}
	fmt.Printf("%s summary: %d done, %d skipped, %d failed\n", stage, done, skipped, failed)
	if failed > 0 {
		os.Exit(1)
	}
}

func runCmd(args []string) {
	cfg := pipeline.DefaultConfig()
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	authFile := fs.String("auth", "", "legacy auth file mode (no database)")
	fs.StringVar(&cfg.LibraryDir, "library", cfg.LibraryDir, "library output dir")
	fs.StringVar(&cfg.WorkDir, "work", cfg.WorkDir, "staging dir")
	fs.StringVar(&cfg.StatePath, "state", cfg.StatePath, "run state file")
	fs.StringVar(&cfg.Marketplace, "marketplace", "", "marketplace (us, ca, uk, de, ...)")
	fs.StringVar(&cfg.Prefer, "prefer", cfg.Prefer, "best | aaxc | aax")
	fs.StringVar(&cfg.Naming, "naming", "", "output template (default {author}/{title}/{title}.m4b)")
	asinFlag := fs.String("asin", "", "comma-separated ASIN(s)")
	all := fs.Bool("all", false, "process every book in the database")
	since := fs.String("since", "", "only items added since YYYY-MM-DD or RFC3339")
	dryRun := fs.Bool("dry-run", false, "show what would happen")
	overwrite := fs.Bool("overwrite", false, "re-download / overwrite existing output")
	keepSource := fs.Bool("keep-source", false, "keep intermediate files")
	failFast := fs.Bool("fail-fast", false, "stop on the first failure")
	noSync := fs.Bool("no-sync", false, "do not sync the library before running")
	fs.Parse(args)

	var asins []string
	if *asinFlag != "" {
		for _, a := range strings.Split(*asinFlag, ",") {
			if a = strings.TrimSpace(a); a != "" {
				asins = append(asins, a)
			}
		}
	}
	if len(asins) == 0 && !*all && *since == "" {
		fmt.Fprintln(os.Stderr, "error: use -asin, -all, or -since")
		os.Exit(2)
	}
	cfg.Overwrite = *overwrite
	cfg.KeepSource = *keepSource

	ctx, cancel := context.WithTimeout(context.Background(), 48*time.Hour)
	defer cancel()

	if *authFile != "" {
		cfg.AuthFile = *authFile
		cfg.Store = nil
	} else {
		st := openDB(*db)
		defer st.Close()
		auth, client := authClient(st)
		cfg.Store = st
		cfg.Auth = auth
		if !*noSync {
			full := st.GetMeta("last_library_sync") == ""
			res, err := st.Sync(ctx, client, full)
			if err != nil {
				fatal(err)
			}
			fmt.Printf("library sync: %d fetched, %d new\n", res.Fetched, res.New)
		}
	}

	p, err := pipeline.New(cfg)
	if err != nil {
		fatal(err)
	}
	results, err := p.Run(ctx, pipeline.RunOptions{
		ASINs:    asins,
		All:      *all,
		Since:    *since,
		DryRun:   *dryRun,
		FailFast: *failFast,
	})
	if err != nil {
		fatal(err)
	}
	var done, skipped, failed int
	for _, r := range results {
		switch r.Status {
		case pipeline.StatusDone:
			done++
		case pipeline.StatusSkipped:
			skipped++
		case pipeline.StatusFailed:
			failed++
		}
	}
	fmt.Printf("\nsummary: %d done, %d skipped, %d failed\n", done, skipped, failed)
	if failed > 0 {
		os.Exit(1)
	}
}

// daemonCmd is the headless scheduler: the replacement for a cron entry or
// latest.sh on a NAS. It runs once immediately, then sleeps until the next
// scheduled slot until SIGINT/SIGTERM.
func daemonCmd(args []string) {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	dailyAt := fs.String("schedule", "03:30", `daily run time in local time "HH:MM" (empty disables)`)
	interval := fs.Duration("interval", 0, "also run every N hours, e.g. 6h or 24h (0 = off)")
	once := fs.Bool("once", false, "run once and exit")
	library := fs.String("library", pipeline.DefaultConfig().LibraryDir, "library output dir")
	work := fs.String("work", pipeline.DefaultConfig().WorkDir, "staging dir")
	prefer := fs.String("prefer", pipeline.DefaultConfig().Prefer, "best | aaxc | aax")
	marketplace := fs.String("marketplace", "", "marketplace (us, ca, uk, de, ...)")
	noSync := fs.Bool("no-sync", false, "do not sync the library before each run")
	fs.Parse(args)

	spec := schedule.Spec{Enabled: true, Interval: *interval}
	if strings.TrimSpace(*dailyAt) != "" {
		clock, err := schedule.NormalizeClock(*dailyAt)
		if err != nil {
			fatal(err)
		}
		spec.DailyAt = clock
	}
	if !spec.Valid() {
		fatal(fmt.Errorf("nothing to schedule: pass -schedule HH:MM, -interval 6h, or both"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st := openDB(*db)
	defer st.Close()
	auth, client := authClient(st)

	cfg := pipeline.DefaultConfig()
	cfg.LibraryDir = *library
	cfg.WorkDir = *work
	cfg.Prefer = *prefer
	cfg.Marketplace = *marketplace
	cfg.Store = st
	cfg.Auth = auth

	fmt.Printf("daemon: schedule=%s interval=%s once=%v library=%s\n",
		orNone(spec.DailyAt), spec.Interval, *once, cfg.LibraryDir)

	for {
		failed := runDaemonCycle(ctx, st, client, cfg, *noSync)
		now := time.Now()
		_ = st.SetMeta("schedule_last_run", now.Format(time.RFC3339))

		if ctx.Err() != nil {
			fmt.Println("daemon: stopping")
			if *once && failed > 0 {
				os.Exit(1)
			}
			return
		}
		if *once {
			if failed > 0 {
				os.Exit(1)
			}
			return
		}

		next, ok := spec.Next(now, now)
		if !ok {
			fatal(fmt.Errorf("nothing to schedule"))
		}
		_ = st.SetMeta("schedule_next_run", next.Format(time.RFC3339))
		fmt.Printf("daemon: next run %s (%s)\n", next.Format("2006-01-02 15:04 MST"), time.Until(next).Round(time.Second))

		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			fmt.Println("daemon: stopping")
			return
		case <-timer.C:
		}
	}
}

// runDaemonCycle performs one incremental sync plus an all-books run and
// returns the number of books that failed.
func runDaemonCycle(ctx context.Context, st *store.Store, client *audible.Client, cfg pipeline.Config, noSync bool) int {
	started := time.Now()
	fmt.Printf("\ndaemon: run starting %s\n", started.Format("2006-01-02 15:04:05"))

	// A single book can take a while on a slow link; keep the same generous
	// budget as the interactive "run" command.
	runCtx, cancel := context.WithTimeout(ctx, 48*time.Hour)
	defer cancel()

	if !noSync {
		full := st.GetMeta("last_library_sync") == ""
		res, err := st.Sync(runCtx, client, full)
		if err != nil {
			fmt.Fprintf(os.Stderr, "daemon: sync warning: %v\n", err)
		} else {
			fmt.Printf("daemon: library sync: %d fetched, %d new\n", res.Fetched, res.New)
		}
	}

	p, err := pipeline.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon: %v\n", err)
		return 1
	}
	p.Logf = func(format string, args ...any) {
		fmt.Printf("  "+format+"\n", args...)
	}

	results, err := p.Run(runCtx, pipeline.RunOptions{All: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "daemon: %v\n", err)
	}
	var done, skipped, failed int
	for _, r := range results {
		switch r.Status {
		case pipeline.StatusDone:
			done++
		case pipeline.StatusSkipped:
			skipped++
		case pipeline.StatusFailed:
			failed++
		}
	}
	fmt.Printf("daemon: summary: %d done, %d skipped, %d failed in %s\n",
		done, skipped, failed, time.Since(started).Round(time.Second))
	return failed
}

func orNone(value string) string {
	if value == "" {
		return "none"
	}
	return value
}

func listCmd(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	authPath := fs.String("auth", "", "legacy auth file mode")
	marketplace := fs.String("marketplace", "", "marketplace")
	parts := fs.Bool("parts", false, "expand MultiPartBook children")
	limit := fs.Int("limit", 0, "limit items (0 = all)")
	fs.Parse(args)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	var books []store.Book
	var st *store.Store
	if *authPath == "" {
		st = openDB(*db)
		defer st.Close()
		var err error
		books, err = st.ListBooks()
		if err != nil {
			fatal(err)
		}
		if len(books) == 0 {
			_, client := authClient(st)
			if _, err := st.Sync(ctx, client, true); err != nil {
				fatal(err)
			}
			books, _ = st.ListBooks()
		}
	} else {
		auth, err := audible.LoadAuth(*authPath, *marketplace)
		if err != nil {
			fatal(err)
		}
		items, err := audible.New(auth).FullLibrary(ctx, 1000)
		if err != nil {
			fatal(err)
		}
		for _, it := range items {
			books = append(books, store.FromItem(it))
		}
	}
	n := len(books)
	if *limit > 0 && *limit < n {
		n = *limit
	}
	for _, b := range books[:n] {
		item := b.ToItem()
		name, _, ok := audible.PickAAXCodec(item)
		aax := "-"
		if ok {
			aax = name
		}
		fmt.Printf("%-12s %-14s aax=%-12s %-8s %s — %s\n", b.ASIN, b.DeliveryType, aax, b.Status, b.Title, first(b.Authors))
		if *parts && b.DeliveryType == "MultiPartBook" && st != nil {
			children, err := st.PartItems(b.ASIN)
			if err != nil || len(children) == 0 {
				children, err = st.SyncParts(ctx, audible.New(mustAuth(st)), b.ASIN)
				if err != nil {
					fmt.Fprintf(os.Stderr, "  parts error: %v\n", err)
					continue
				}
			}
			for i, c := range children {
				cn, _, cok := audible.PickAAXCodec(c)
				caax := "-"
				if cok {
					caax = cn
				}
				fmt.Printf("  %02d %-12s aax=%-12s %dh\n", i+1, c.ASIN, caax, c.RuntimeLengthMin/60)
			}
		}
	}
}

func syncCmd(args []string) {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	full := fs.Bool("full", false, "full library sync")
	fs.Parse(args)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	st := openDB(*db)
	defer st.Close()
	_, client := authClient(st)
	res, err := st.Sync(ctx, client, *full)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("sync: %d fetched, %d new (full=%v)\n", res.Fetched, res.New, res.Full)
}

func reconcileCmd(args []string) {
	fs := flag.NewFlagSet("reconcile", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	library := fs.String("library", pipeline.DefaultConfig().LibraryDir, "library dir")
	fs.Parse(args)
	st := openDB(*db)
	defer st.Close()
	res, err := st.Reconcile(*library)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("reconcile: %d scanned, %d linked, %d unmatched, %d missing\n",
		res.Scanned, res.Linked, res.Unmatched, res.Missing)
}

func authCmd(args []string) {
	if len(args) == 0 || args[0] != "import" {
		fmt.Fprintln(os.Stderr, "usage: audiliberate auth import -auth audible.json [-marketplace us]")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("auth import", flag.ExitOnError)
	db := fs.String("db", defaultDB(), "database path")
	authPath := fs.String("auth", "", "audible-cli auth file")
	marketplace := fs.String("marketplace", "", "marketplace")
	fs.Parse(args[1:])
	if *authPath == "" {
		fatal(fmt.Errorf("-auth is required"))
	}
	st := openDB(*db)
	defer st.Close()
	if err := st.ImportAuthFile(*authPath, *marketplace); err != nil {
		fatal(err)
	}
	af, mp, err := st.LoadAuth()
	if err != nil {
		fatal(err)
	}
	fmt.Printf("imported device for %s (%s), activation bytes=%v\n", af.CustomerInfo.Name, mp, af.ActivationBytes != "")
}

func verifyCmd(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	file := fs.String("file", "", "m4b file")
	jsonOut := fs.Bool("json", false, "JSON output")
	fs.Parse(args)
	if *file == "" {
		fatal(fmt.Errorf("-file is required"))
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		fatal(err)
	}
	boxes, err := mp4.Parse(data)
	if err != nil {
		fatal(err)
	}
	ftyp := mp4.Top(boxes, "ftyp")
	moov := mp4.Top(boxes, "moov")
	if ftyp == nil || moov == nil {
		fatal(fmt.Errorf("not an MP4"))
	}
	audio := mp4.Track(moov, data, "soun")
	if audio == nil {
		fatal(fmt.Errorf("no audio track"))
	}
	samples, err := mp4.Samples(data, audio.Find("stbl"))
	if err != nil {
		fatal(err)
	}
	dur, _ := mp4.Duration(data, moov.Find("mvhd"))
	chapters := 0
	if text := mp4.Track(moov, data, "text"); text != nil {
		if ch, err := mp4.Samples(data, text.Find("stbl")); err == nil {
			chapters = len(ch)
		}
	}
	out := map[string]any{
		"file":     *file,
		"brand":    string(data[ftyp.Offset+8 : ftyp.Offset+12]),
		"duration": dur,
		"samples":  len(samples),
		"chapters": chapters,
		"cover":    moov.Find("covr") != nil,
		"bytes":    len(data),
	}
	if info, ierr := mp4.ReadInfo(*file); ierr == nil {
		out["tags"] = info.Tags
	}
	if *jsonOut {
		raw, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(raw))
		return
	}
	fmt.Printf("%s: brand=%s duration=%.1fs samples=%d chapters=%d cover=%v bytes=%d\n",
		*file, out["brand"], dur, len(samples), chapters, out["cover"], len(data))
}

func first(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}

func mustAuth(st *store.Store) *audible.Auth {
	a, err := st.Auth()
	if err != nil {
		fatal(err)
	}
	return a
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
