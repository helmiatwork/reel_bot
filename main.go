// Reelbot: curated video library. `reelbot serve` runs the HTTP API + dashboard,
// `reelbot mcp` runs the same CRUD as an MCP server over stdio. No AI is called server-side.
package main

import (
	"bufio"
	"context"
	"embed"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

//go:embed all:analytics-dashboard
var dashFS embed.FS

// loadEnv reads KEY=VALUE lines from path into the environment without overriding existing vars.
func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		if line == "" || line[0] == '#' || !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if _, set := os.LookupEnv(strings.TrimSpace(k)); !set {
			os.Setenv(strings.TrimSpace(k), v)
		}
	}
}

// stopSignals end serve cleanly, killing a running render.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

func main() {
	exe, _ := os.Executable()
	root := filepath.Dir(exe)
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(wd, ".env")); err == nil {
			root = wd
		}
	}
	loadEnv(filepath.Join(root, ".env"))

	dir := os.Getenv("LIBRARY_DIR")
	if dir == "" {
		dir = filepath.Join(root, "library")
	}
	ctx := context.Background()
	lib, err := OpenLibrary(ctx, os.Getenv("DATABASE_URL"), dir)
	if err != nil {
		log.Fatalf("library: %v", err)
	}

	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "mcp":
		if err := RunMCP(ctx, lib); err != nil {
			log.Fatal(err)
		}
	case "serve":
		dash, _ := fs.Sub(dashFS, "analytics-dashboard")
		addr := os.Getenv("REELBOT_ADDR")
		if addr == "" {
			addr = "127.0.0.1:8000"
		}
		workers, _ := strconv.Atoi(os.Getenv("DOWNLOAD_WORKERS"))
		if workers < 1 {
			workers = 2
		}
		// Listen first: a second copy on the same port must fail before it starts any work.
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Fatal(err)
		}
		lib.StartDownloadWorkers(ctx, workers)
		// A render runs in its own process group, so a signal has to be caught to kill it.
		stopCtx, stop := signal.NotifyContext(ctx, stopSignals...)
		defer stop()
		rendered := lib.StartRenderWorker(stopCtx)
		srv := &http.Server{Handler: NewServer(lib, dash)}
		go func() {
			<-stopCtx.Done()
			srv.Close()
		}()
		log.Printf("reelbot listening on http://%s (library dir %s)", addr, dir)
		err = srv.Serve(ln)
		stop()
		<-rendered
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	default:
		log.Fatalf("usage: reelbot [serve|mcp]")
	}
}
