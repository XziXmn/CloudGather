package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/api"
	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/web"
)

func main() {
	if len(os.Args) < 2 {
		runServe(nil)
		return
	}
	switch os.Args[1] {
	case "serve":
		runServe(os.Args[2:])
	case "mcp":
		runMCP(os.Args[2:])
	case "cli":
		runCLI(os.Args[2:])
	case "migrate":
		runMigrate(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	default:
		runServe(os.Args[1:])
	}
}

func openServer(dataDir string) (*api.Server, error) {
	db, err := store.Open(filepath.Join(dataDir, "cirro.db"))
	if err != nil {
		return nil, err
	}
	distFS, err := web.DistFS()
	if err != nil {
		log.Printf("warning: embedded web dist unavailable: %v", err)
	}
	return api.NewServer(db, dataDir, distFS), nil
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8086", "HTTP listen address")
	dataDir := fs.String("data", "v2-data", "Data directory for SQLite WAL & backups")
	_ = fs.Parse(args)

	srv, err := openServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer srv.DB.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := srv.Scheduler.Start(ctx); err != nil {
		log.Printf("scheduler start warning: %v", err)
	}
	if err := srv.MediaWarp.SyncProxy(); err != nil {
		log.Printf("mediawarp proxy start warning: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("Cirro %s listening on http://%s (data: %s)", api.AppVersion, *addr, *dataDir)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		log.Printf("http server error: %v", err)
	}
	// Graceful shutdown order:
	// 1. Stop accepting new HTTP/SSE/MediaWarp traffic immediately
	srv.BeginShutdown()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		_ = httpSrv.Close()
	}
	srv.MediaWarp.StopProxy()
	// 2. Halt event/cron triggers so no new runs start
	srv.WebhookDisp.Stop()
	srv.Scheduler.Stop()
	// 3. Cancel & wait for active pipeline runs before closing DB
	runStopCtx, runCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer runCancel()
	srv.Runner.Shutdown(runStopCtx)
}

func runMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dataDir := fs.String("data", "v2-data", "Data directory")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv, err := openServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer srv.DB.Close()
	if err := srv.MCP.ServeStdio(ctx, os.Stdin, os.Stdout); err != nil {
		log.Fatalf("mcp stdio error: %v", err)
	}
}

func runCLI(args []string) {
	fs := flag.NewFlagSet("cli", flag.ExitOnError)
	dataDir := fs.String("data", "v2-data", "Data directory")
	_ = fs.Parse(args)
	pos := fs.Args()
	if len(pos) == 0 {
		fmt.Println("usage: cirro cli [-data dir] <operation.id> [json-args]")
		return
	}
	opID := pos[0]
	rawArgs := json.RawMessage(`{}`)
	if len(pos) > 1 {
		rawArgs = json.RawMessage(pos[1])
	}
	srv, err := openServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer srv.DB.Close()
	out, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), opID, rawArgs)
	if err != nil {
		log.Fatalf("error: %v", err)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(raw))
}

func runMigrate(args []string) {
	fs := flag.NewFlagSet("migrate", flag.ExitOnError)
	from := fs.String("from", "config", "V1 config directory")
	dataDir := fs.String("data", "v2-data", "V2 data directory")
	dry := fs.Bool("dry-run", false, "Preview only without writing")
	_ = fs.Parse(args)

	db, err := store.Open(filepath.Join(*dataDir, "cirro.db"))
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()
	rep, err := db.MigrateV1Config(*from, *dry)
	if err != nil {
		log.Fatalf("migrate failed: %v", err)
	}
	raw, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(raw))
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	dataDir := fs.String("data", "v2-data", "V2 data directory")
	_ = fs.Parse(args)

	srv, err := openServer(*dataDir)
	if err != nil {
		log.Fatalf("doctor FAILED: %v", err)
	}
	defer srv.DB.Close()
	res, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "system.health", nil)
	if err != nil {
		log.Fatalf("doctor FAILED: %v", err)
	}
	raw, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(raw))
}
