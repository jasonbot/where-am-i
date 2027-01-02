package main

import (
	"flag"
	"fmt"

	"github.com/jasonbot/where-am-i/internal/overture"
)

func runPrune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ExitOnError)
	disk := fs.String("disk", cacheDir()+"/blocks", "block cache directory")
	maxMB := fs.Int64("max", 2048, "keep the cache under this many megabytes (0 = no cap)")
	release := fs.String("release", "", "keep only this release's blocks (default: the current release)")
	addCatalogFlags(fs)
	allReleases := fs.Bool("all-releases", false, "keep blocks from every release")
	dry := fs.Bool("dry-run", false, "report what would be removed, remove nothing")
	_ = fs.Parse(args)

	keep := *release
	if keep == "" && !*allReleases {
		rel, err := newCatalog("").Latest()
		if err != nil {
			return fmt.Errorf("cannot resolve the current release (pass -release or -all-releases): %w", err)
		}
		keep = rel
	}
	st, err := overture.Reap(overture.ReapOptions{
		Dir:         *disk,
		MaxBytes:    *maxMB << 20,
		KeepRelease: keep,
		DryRun:      *dry,
	})
	if err != nil {
		return err
	}
	if keep != "" {
		fmt.Printf("keeping release %s\n", keep)
	}
	if *dry {
		fmt.Printf("dry run: would free %.1f MB\n", float64(st.Freed)/1e6)
	}
	fmt.Println(st.String())
	return nil
}
