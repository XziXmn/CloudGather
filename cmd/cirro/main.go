package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/XziXmn/CloudGather/v2/internal/api"
	"github.com/XziXmn/CloudGather/v2/internal/bus"
	"github.com/XziXmn/CloudGather/v2/internal/engine"
	_ "github.com/XziXmn/CloudGather/v2/internal/slots/storage/providers/all"
	"github.com/XziXmn/CloudGather/v2/internal/store"
	"github.com/XziXmn/CloudGather/v2/web"
)

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func parseHealthcheckURL(addr string) (string, error) {
	a := strings.TrimSpace(addr)
	if a == "" {
		a = envOrDefault("CIRRO_ADDR", "127.0.0.1:8086")
	}
	if strings.Contains(a, "://") {
		u, err := url.Parse(a)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("invalid healthcheck URL: %q", addr)
		}
		trimmed := strings.TrimRight(a, "/")
		if strings.TrimRight(u.Path, "/") == "/api/v2/health" {
			return trimmed, nil
		}
		return trimmed + "/api/v2/health", nil
	}
	host, port, err := net.SplitHostPort(a)
	if err != nil {
		return "", fmt.Errorf("invalid healthcheck address %q: %w", addr, err)
	}
	pnum, perr := strconv.Atoi(port)
	if perr != nil || pnum < 1 || pnum > 65535 {
		return "", fmt.Errorf("invalid healthcheck port in %q", addr)
	}
	switch strings.Trim(host, "[]") {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return fmt.Sprintf("http://%s/api/v2/health", net.JoinHostPort(host, port)), nil
}

func healthcheckURL(addr string) string {
	target, err := parseHealthcheckURL(addr)
	if err != nil {
		return strings.TrimSpace(addr)
	}
	return target
}

func runHealthcheck(addr string) error {
	target, err := parseHealthcheckURL(addr)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		return fmt.Errorf("healthcheck request failed (%s): %w", target, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck unexpected status %d (%s)", resp.StatusCode, target)
	}
	var payload struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		return fmt.Errorf("healthcheck invalid JSON (%s): %w", target, err)
	}
	if !payload.OK {
		return fmt.Errorf("healthcheck reported ok=false (%s)", target)
	}
	return nil
}

func buildDoctorReport(dataDir string) (map[string]any, error) {
	writable := true
	writeErr := ""
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		writable = false
		writeErr = err.Error()
	} else {
		probe, err := os.CreateTemp(dataDir, ".cirro-doctor-*")
		if err != nil {
			writable = false
			writeErr = err.Error()
		} else {
			name := probe.Name()
			if _, werr := probe.WriteString("ok"); werr != nil {
				writable = false
				writeErr = werr.Error()
			}
			_ = probe.Close()
			_ = os.Remove(name)
		}
	}

	if !writable {
		ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
		return map[string]any{
			"ok":               false,
			"version":          api.AppVersion,
			"dataDir":          dataDir,
			"dataWritable":     false,
			"sqliteQuickCheck": "skipped",
			"ffmpegAvailable":  ffmpegErr == nil && ffmpegPath != "",
			"ffmpegPath":       ffmpegPath,
			"writeError":       writeErr,
		}, nil
	}

	srv, err := openHeadlessServer(dataDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		stopServerQuietly(srv)
		_ = srv.DB.Close()
	}()

	quickCheck := ""
	if err := srv.DB.SQL().QueryRow(`PRAGMA quick_check`).Scan(&quickCheck); err != nil {
		quickCheck = "error: " + err.Error()
	}

	ffmpegPath, ffmpegErr := exec.LookPath("ffmpeg")
	ffmpegAvailable := ffmpegErr == nil && ffmpegPath != ""

	health, err := srv.Bus.Call(context.Background(), bus.AdminPrincipal(), "system.health", nil)
	if err != nil {
		return nil, err
	}

	report := map[string]any{
		"ok":               writable && quickCheck == "ok",
		"version":          api.AppVersion,
		"dataDir":          dataDir,
		"dataWritable":     writable,
		"sqliteQuickCheck": quickCheck,
		"ffmpegAvailable":  ffmpegAvailable,
		"ffmpegPath":       ffmpegPath,
		"health":           health,
	}
	if writeErr != "" {
		report["writeError"] = writeErr
	}
	return report, nil
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Cirro %s — 媒体同步、STRM 工作流、MediaWarp 与 MCP 自动化服务

用法:
  cirro <command> [flags]

子命令:
  serve         启动 Web UI、REST API、Webhook 与 MediaWarp 反代（默认）
  mcp           以 Stdio JSON-RPC 模式启动 MCP 服务
  cli [op|list] 列出或直接调用内部总线操作（如 cirro cli list / cirro cli system.health）
  migrate       无损迁移 V1 JSON 配置至 SQLite WAL
  doctor        运行环境与数据库自检（可写性 / SQLite quick_check / ffmpeg / 系统状态）
  healthcheck   探测运行中的 HTTP /api/v2/health 端点（适用于容器 HEALTHCHECK）
  version       输出当前版本号
  help          显示本帮助信息

环境变量:
  CIRRO_ADDR    默认监听地址（默认 127.0.0.1:8086）
  CIRRO_DATA    默认数据目录（默认 v2-data）
`, api.AppVersion)
}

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
	case "healthcheck":
		fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
		addr := fs.String("addr", envOrDefault("CIRRO_ADDR", "127.0.0.1:8086"), "Target HTTP address or URL")
		if err := fs.Parse(os.Args[2:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(0)
			}
			os.Exit(2)
		}
		if err := runHealthcheck(*addr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("ok")
	case "version", "-v", "--version":
		fmt.Printf("cirro %s\n", api.AppVersion)
	case "help", "-h", "--help":
		printUsage(os.Stdout)
	default:
		if strings.HasPrefix(os.Args[1], "-") {
			runServe(os.Args[1:])
			return
		}
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

func openServer(dataDir string) (*api.Server, error) {
	return openServerWithMode(dataDir, false)
}

func openHeadlessServer(dataDir string) (*api.Server, error) {
	return openServerWithMode(dataDir, true)
}

func openServerWithMode(dataDir string, headless bool) (*api.Server, error) {
	db, err := store.Open(filepath.Join(dataDir, "cirro.db"))
	if err != nil {
		return nil, err
	}
	distFS, err := web.DistFS()
	if err != nil {
		log.Printf("warning: embedded web dist unavailable: %v", err)
	}
	return api.NewServerWithOptions(db, dataDir, distFS, headless), nil
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", envOrDefault("CIRRO_ADDR", "127.0.0.1:8086"), "HTTP listen address")
	dataDir := fs.String("data", envOrDefault("CIRRO_DATA", "v2-data"), "Data directory for SQLite WAL & backups")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	// Bind listen socket before touching DB run state or starting background workers,
	// so a duplicate process failing with "address already in use" won't abort live runs.
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatalf("listen failed (%s): %v", *addr, err)
	}
	defer ln.Close()

	srv, err := openServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer srv.DB.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := srv.DB.RecoverStaleRuns(); err != nil {
		log.Printf("recover stale runs warning: %v", err)
	}
	if err := srv.Scheduler.Start(ctx); err != nil {
		log.Printf("scheduler start warning: %v", err)
	}
	if err := srv.MediaWarp.SyncProxy(); err != nil {
		log.Printf("mediawarp proxy start warning: %v", err)
	}

	cleanStaleUploadTempFiles(os.TempDir(), time.Hour)

	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	if host, _, herr := net.SplitHostPort(ln.Addr().String()); herr == nil && !store.IsLoopbackHost(host) {
		if sys, serr := srv.DB.GetSystemSettings(); serr == nil && (!sys.AuthEnabled || sys.AdminPassword == "") {
			log.Printf("SECURITY WARNING: listening on non-loopback address %s with admin authentication DISABLED; enable password auth in Settings ASAP!", ln.Addr().String())
		}
	}
	go func() {
		log.Printf("Cirro %s listening on http://%s (data: %s)", api.AppVersion, ln.Addr().String(), *dataDir)
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case err := <-errCh:
		serveErr = err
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
	mwStopCtx, mwStopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer mwStopCancel()
	srv.MediaWarp.Shutdown(mwStopCtx)
	// 2. Stop background dispatchers/schedulers/subscription engine
	srv.WebhookDisp.Stop()
	srv.Scheduler.Stop()
	subStopCtx, subCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer subCancel()
	if srv.SubEngine != nil {
		srv.SubEngine.StopWithContext(subStopCtx)
	}
	// 3. Cancel & wait for active pipeline runs and active cleanups before closing DB
	runStopCtx, runCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer runCancel()
	srv.Runner.Shutdown(runStopCtx)
	clnStopCtx, clnStopCancel := context.WithTimeout(context.Background(), 8*time.Second)
	engine.WaitActiveCleanups(clnStopCtx)
	clnStopCancel()
	if serveErr != nil {
		_ = srv.DB.Close()
		os.Exit(1)
	}
}

func stopServerQuietly(srv *api.Server) {
	if srv == nil {
		return
	}
	srv.BeginShutdown()
	if srv.WebhookDisp != nil {
		srv.WebhookDisp.Stop()
	}
	if srv.Scheduler != nil {
		srv.Scheduler.Stop()
	}
	if srv.SubEngine != nil {
		subCtx, subCancel := context.WithTimeout(context.Background(), 5*time.Second)
		srv.SubEngine.StopWithContext(subCtx)
		subCancel()
	}
	if srv.MediaWarp != nil {
		mwCtx, mwCancel := context.WithTimeout(context.Background(), 5*time.Second)
		srv.MediaWarp.Shutdown(mwCtx)
		mwCancel()
	}
	if srv.Runner != nil {
		runCtx, runCancel := context.WithTimeout(context.Background(), 5*time.Second)
		srv.Runner.Shutdown(runCtx)
		runCancel()
	}
	clnCtx, clnCancel := context.WithTimeout(context.Background(), 5*time.Second)
	engine.WaitActiveCleanups(clnCtx)
	clnCancel()
}

func runMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	dataDir := fs.String("data", envOrDefault("CIRRO_DATA", "v2-data"), "Data directory")
	permsFlag := fs.String("perms", envOrDefault("CIRRO_MCP_STDIO_PERMS", "read,run"), "Comma-separated MCP permissions (read,run,config,clean)")
	allowHuman := fs.Bool("allow-human", false, "Opt in to human-level principal for local stdio MCP (disables AI guardrails)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	allowedSet := map[string]bool{
		bus.PermRead:   true,
		bus.PermRun:    true,
		bus.PermConfig: true,
		bus.PermClean:  true,
	}
	var perms []string
	seen := map[string]bool{}
	for _, tok := range strings.Split(*permsFlag, ",") {
		p := strings.ToLower(strings.TrimSpace(tok))
		if p == "" || seen[p] {
			continue
		}
		if !allowedSet[p] {
			fmt.Fprintf(os.Stderr, "invalid --perms value: %s\n", p)
			os.Exit(2)
		}
		seen[p] = true
		perms = append(perms, p)
	}
	if len(perms) == 0 {
		fmt.Fprintln(os.Stderr, "at least one valid permission is required via --perms")
		os.Exit(2)
	}
	principal := bus.Principal{
		ID:    "stdio-mcp",
		Name:  "Stdio MCP",
		Kind:  "ai",
		Perms: perms,
	}
	if *allowHuman {
		principal.Kind = "human"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv, err := openHeadlessServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer func() {
		stopServerQuietly(srv)
		_ = srv.DB.Close()
	}()
	log.Printf("cirro mcp stdio ready (kind=%s perms=%v)", principal.Kind, principal.Perms)
	if err := srv.MCP.ServeStdioWithPrincipal(ctx, principal, os.Stdin, os.Stdout); err != nil {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			return
		}
		log.Printf("mcp stdio error: %v", err)
		stopServerQuietly(srv)
		_ = srv.DB.Close()
		os.Exit(1)
	}
}

func hasTrailingCLIFlag(pos []string) bool {
	if len(pos) < 2 {
		return false
	}
	for _, a := range pos[1:] {
		t := strings.TrimSpace(a)
		if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			return true
		}
	}
	return false
}

func applyCLIPipelineSyncDefault(opID string, rawArgs json.RawMessage, forceSync bool) json.RawMessage {
	if opID != "pipeline.run" {
		return rawArgs
	}
	var m map[string]any
	if err := json.Unmarshal(rawArgs, &m); err != nil {
		return rawArgs
	}
	if m == nil {
		m = map[string]any{}
	}
	if forceSync {
		m["sync"] = true
	} else if _, exists := m["sync"]; !exists {
		m["sync"] = true
	}
	if b, merr := json.Marshal(m); merr == nil {
		return b
	}
	return rawArgs
}

func runCLI(args []string) {
	fs := flag.NewFlagSet("cli", flag.ContinueOnError)
	dataDir := fs.String("data", envOrDefault("CIRRO_DATA", "v2-data"), "Data directory")
	syncFlag := fs.Bool("sync", false, "Wait synchronously for supported operations (e.g. pipeline.run)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	pos := fs.Args()
	if hasTrailingCLIFlag(pos) {
		fmt.Fprintln(os.Stderr, "选项参数须位于操作名之前（例如：cirro cli --sync pipeline.run '{\"id\":\"...\"}'）")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := openHeadlessServer(*dataDir)
	if err != nil {
		log.Fatalf("init failed: %v", err)
	}
	defer func() {
		stopServerQuietly(srv)
		_ = srv.DB.Close()
	}()

	if len(pos) == 0 || pos[0] == "list" {
		ops := srv.Bus.List()
		out := make([]map[string]string, 0, len(ops))
		for _, op := range ops {
			out = append(out, map[string]string{
				"id":      op.ID,
				"perm":    op.Perm,
				"summary": op.Summary,
			})
		}
		raw, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(raw))
		return
	}

	opID := pos[0]
	rawArgs := json.RawMessage(`{}`)
	if len(pos) > 1 {
		rawArgs = json.RawMessage(pos[1])
	}
	rawArgs = applyCLIPipelineSyncDefault(opID, rawArgs, *syncFlag)
	out, err := srv.Bus.Call(ctx, bus.AdminPrincipal(), opID, rawArgs)
	if err != nil {
		log.Printf("error: %v", err)
		stopServerQuietly(srv)
		_ = srv.DB.Close()
		os.Exit(1)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(raw))
}

func runMigrate(args []string) {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	from := fs.String("from", "config", "V1 config directory")
	dataDir := fs.String("data", envOrDefault("CIRRO_DATA", "v2-data"), "V2 data directory")
	dry := fs.Bool("dry-run", false, "Preview only without writing")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	dbPath := filepath.Join(*dataDir, "cirro.db")
	if *dry {
		if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
			rep, err := store.PreviewV1ConfigWithoutDB(*from)
			if err != nil {
				log.Fatalf("migrate failed: %v", err)
			}
			raw, _ := json.MarshalIndent(rep, "", "  ")
			fmt.Println(string(raw))
			return
		}
	}
	db, err := store.Open(dbPath)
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
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	dataDir := fs.String("data", envOrDefault("CIRRO_DATA", "v2-data"), "V2 data directory")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		os.Exit(2)
	}

	report, err := buildDoctorReport(*dataDir)
	if err != nil {
		log.Fatalf("doctor FAILED: %v", err)
	}
	raw, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(raw))
	if ok, _ := report["ok"].(bool); !ok {
		os.Exit(1)
	}
}

func cleanStaleUploadTempFiles(dir string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, "cirro-gy-up-") && !strings.HasPrefix(name, "cirro-p123-up-") {
			continue
		}
		info, ierr := ent.Info()
		if ierr != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}
