// cheshire-mcp serves Cheshire's built-in integrations (today, the calculator) as standalone MCP
// servers (docs/mcp.md): the same code the hub runs in its own process, for another MCP client
// or for a hub on another machine.
//
//	cheshire-mcp list
//	cheshire-mcp serve <name>                 # stdio
//	cheshire-mcp serve <name> -http :8090     # Streamable HTTP at /mcp
//
// Settings are the same environment variables as the hub's: HOME_TIMEZONE (the calculator's
// clock). CHESHIRE_MCP_TOKEN, if set, is required from HTTP clients as `Authorization: Bearer …`.
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	// Time zone tables are built in: distroless has no zoneinfo, and the clock needs HOME_TIMEZONE.
	_ "time/tzdata"

	"github.com/alice-and-cheshire/cheshire/internal/mcpserver"
	"github.com/alice-and-cheshire/cheshire/internal/settings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// version is the image version (-ldflags "-X main.version=…").
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: cheshire-mcp list | cheshire-mcp serve <name> [-http :8090]")
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "list":
		list(stdout)
		return 0
	case "serve":
		return serve(args[1:], stderr)
	case "-h", "-help", "--help", "help":
		usage(stdout)
		return 0
	}
	usage(stderr)
	return 2
}

func list(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tTOOLS\tTITLE")
	for _, b := range mcpserver.List() {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", b.Name, strings.Join(b.Tools, ","), b.Title)
	}
	_ = tw.Flush()
}

func serve(args []string, stderr io.Writer) int {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		usage(stderr)
		return 2
	}
	name := args[0]
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("http", "", "serve Streamable HTTP on this address (path /mcp) instead of stdio")
	level := fs.String("log-level", settings.String(settings.Env, "CHESHIRE_LOG_LEVEL", "info"), "debug, info, warn, error")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	// In stdio mode stdout carries the protocol: the log goes to stderr only.
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*level)); err != nil {
		lvl = slog.LevelInfo
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: lvl})).With("server", name)

	srv, err := build(name, log)
	if err != nil {
		log.Error("cannot build the server", "err", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *addr == "" {
		log.Info("serving MCP over stdio", "version", version)
		if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("stdio", "err", err)
			return 1
		}
		return 0
	}
	return serveHTTP(ctx, log, srv, *addr, strings.TrimSpace(os.Getenv("CHESHIRE_MCP_TOKEN")))
}

// build builds the server name with dependencies from the environment.
func build(name string, log *slog.Logger) (*mcp.Server, error) {
	loc := time.Local
	if tz := settings.String(settings.Env, "HOME_TIMEZONE", ""); tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, fmt.Errorf("HOME_TIMEZONE: %w", err)
		}
		loc = l
	}
	now := func() time.Time { return time.Now().In(loc) }
	return mcpserver.New(name, mcpserver.Deps{Log: log, Now: now, Version: version})
}

func serveHTTP(ctx context.Context, log *slog.Logger, srv *mcp.Server, addr, token string) int {
	mux := http.NewServeMux()
	mux.Handle("/mcp", requireToken(token, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	hs := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
	}()
	log.Info("serving MCP over HTTP", "addr", addr, "path", "/mcp", "token", token != "", "version", version)
	if token == "" {
		log.Warn("CHESHIRE_MCP_TOKEN is empty: anyone who reaches the port can call the tools")
	}
	if err := hs.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("http", "err", err)
		return 1
	}
	return 0
}

// requireToken demands a Bearer token on every request; an empty token means no check.
func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
