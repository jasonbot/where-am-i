package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/jasonbot/where-am-i/internal/api"
	"github.com/jasonbot/where-am-i/internal/overture"
	"github.com/jasonbot/where-am-i/internal/where"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func buildService(release string, block int64, disk string, debug bool) *where.Service {
	f := overture.NewFetcher(overture.FetchOptions{BlockSize: block, Dir: disk})
	af := overture.NewFetcher(overture.FetchOptions{BlockSize: 128 << 10, Dir: disk})
	svc := &where.Service{Cat: newCatalog(release), Fetch: f, ArchiveFetch: af, IndexDir: cacheDir(),
		BlockDir: disk, TaxDir: disk, TransitDir: cacheDir() + "/transit"}
	if debug {
		svc.Debug = func(format string, a ...any) { fmt.Fprintf(os.Stderr, "  · "+format+"\n", a...) }
	}
	return svc
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", ":8787", "listen address")
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "parquet fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	debug := fs.Bool("debug", false, "log one line per phase to stderr")
	budget := fs.Int64("budget", 32, "megabytes one query may fetch")
	_ = fs.Parse(args)

	svc := buildService(*release, *block, *disk, *debug)
	svc.ByteBudget = *budget << 20
	srv := &http.Server{
		Addr:              *addr,
		Handler:           api.Handler(svc),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	fmt.Fprintf(os.Stderr, "whereami serving %s (GET /v1/whoami, /v1/reverse, /v1/geocode, /v1/poi, /v1/categories)\n", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	release := fs.String("release", "", "pin an Overture release")
	addCatalogFlags(fs)
	block := fs.Int64("block", 1<<20, "parquet fetch block size in bytes")
	disk := fs.String("disk", cacheDir()+"/blocks", "on-disk block cache directory")
	debug := fs.Bool("debug", false, "log one line per phase to stderr")
	budget := fs.Int64("budget", 32, "megabytes one query may fetch")
	_ = fs.Parse(args)

	// stdout carries JSON-RPC only; every diagnostic goes to stderr.
	svc := buildService(*release, *block, *disk, *debug)
	svc.ByteBudget = *budget << 20
	log.SetOutput(os.Stderr)
	srv := api.MCPServer(svc)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return srv.Run(ctx, &mcp.StdioTransport{})
}
