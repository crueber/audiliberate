// Command mergetest exercises the multipart merge path.
//
// Usage:
//
//	mergetest merge OUT part1.m4b part2.m4b ...
//	mergetest parts -db DB -asin ASIN -library DIR -work DIR [flags]
//	mergetest inspect FILE
//
// "merge" combines already-decrypted parts with synthetic metadata. "parts"
// runs the real pipeline with pipeline.Config.ForceParts set, so a multipart
// book skips the whole-book parent AAXC and downloads/merges its child
// AudioParts. "inspect" prints the mp4ff box tree of a file.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/Eyevinn/mp4ff/boxtree"

	"audiliberate/internal/merge"
	"audiliberate/internal/pipeline"
	"audiliberate/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "merge":
		mergeCmd(os.Args[2:])
	case "parts":
		partsCmd(os.Args[2:])
	case "inspect":
		inspectCmd(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  mergetest merge OUT part1.m4b part2.m4b ...")
	fmt.Fprintln(os.Stderr, "  mergetest parts -db DB -asin ASIN -library DIR -work DIR [-prefer best|aaxc|aax] [-keep] [-overwrite]")
	fmt.Fprintln(os.Stderr, "  mergetest inspect FILE")
}

func mergeCmd(args []string) {
	if len(args) < 2 {
		usage()
		os.Exit(2)
	}
	out := args[0]
	parts := args[1:]
	meta := merge.Metadata{
		ASIN:        "TESTPARENT",
		ParentASIN:  "TESTPARENT",
		Title:       "Merge Test",
		Subtitle:    "Two books in one",
		Authors:     []string{"Brandon Sanderson", "Hans Christian Andersen"},
		Narrators:   []string{"Test Narrator"},
		Series:      "Test Series",
		SeriesPart:  "1",
		Publisher:   "Test Publisher",
		Description: "A synthetic merged audiobook used to validate the muxer.",
		Copyright:   "Test copyright",
		Genre:       "Audiobook",
		Date:        "2026",
	}
	res, err := merge.M4B(parts, meta, out)
	if err != nil {
		fatal(err)
	}
	fmt.Printf("merged %d parts -> %s (%d bytes, %.1f min, %d chapters, cover=%v)\n",
		len(parts), out, res.Bytes, res.Duration/60, res.Chapters, res.HasCover)
}

func partsCmd(args []string) {
	cfg := pipeline.DefaultConfig()
	fs := flag.NewFlagSet("parts", flag.ExitOnError)
	db := fs.String("db", "", "database path (required; use a copy, never the live DB)")
	asin := fs.String("asin", "", "multipart parent ASIN (required)")
	fs.StringVar(&cfg.LibraryDir, "library", "/tmp/opencode/merge-fallback-lib", "library output dir")
	fs.StringVar(&cfg.WorkDir, "work", "/tmp/opencode/merge-fallback-work", "staging dir")
	fs.StringVar(&cfg.StatePath, "state", "", "run state file (default WORK/state.json)")
	fs.StringVar(&cfg.Prefer, "prefer", "best", "best | aaxc | aax")
	keep := fs.Bool("keep", false, "keep intermediate download/decrypt files")
	overwrite := fs.Bool("overwrite", false, "re-download and overwrite the output")
	fs.Parse(args)
	if *db == "" || *asin == "" {
		usage()
		os.Exit(2)
	}

	st, err := store.Open(*db)
	if err != nil {
		fatal(err)
	}
	defer st.Close()
	auth, err := st.Auth()
	if err != nil {
		fatal(fmt.Errorf("no auth in %s: %w", *db, err))
	}

	cfg.Store = st
	cfg.Auth = auth
	cfg.ForceParts = true
	cfg.KeepSource = *keep
	cfg.Overwrite = *overwrite

	p, err := pipeline.New(cfg)
	if err != nil {
		fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	results, err := p.Run(ctx, pipeline.RunOptions{ASINs: []string{*asin}, FailFast: true})
	if err != nil {
		fatal(err)
	}
	for _, r := range results {
		fmt.Printf("status=%s mode=%s path=%s bytes=%d duration=%.1fs chapters=%d cover=%v error=%q\n",
			r.Status, r.Mode, r.Path, r.Bytes, r.Duration, r.Chapters, r.HasCover, r.Error)
	}
	if len(results) != 1 || results[0].Status != pipeline.StatusDone {
		os.Exit(1)
	}
}

func inspectCmd(args []string) {
	if len(args) != 1 {
		usage()
		os.Exit(2)
	}
	path := args[0]
	f, err := os.Open(path)
	if err != nil {
		fatal(err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		fatal(err)
	}
	tree, err := boxtree.Decode(f, fi.Size(), "")
	if err != nil {
		fatal(err)
	}
	if err := tree.Fprint(os.Stdout); err != nil {
		fatal(err)
	}
	for _, e := range tree.Errors() {
		fmt.Fprintf(os.Stderr, "box error: %v\n", e)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
