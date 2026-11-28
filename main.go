// Command split serves split.theodoretliu.com: a small JSON API over SQLite
// plus the React SPA, embedded in the binary.
//
// Configuration (environment):
//
//	PORT           listen port (default 8080)
//	DATABASE_PATH  SQLite file (default data/development.sqlite)
//	COOKIE_SECRET  key (32+ bytes) that signs the user_id cookie deciding who
//	               may edit a split. Required unless SPLIT_ENV=development.
//	PUBLIC_URL     the site's origin, for links the MCP tools return
//	               (default https://split.theodoretliu.com)
//	MCP_HOST       the host name the MCP server (/mcp) is served on, alone
//	               (default mcp.split.theodoretliu.com; with
//	               SPLIT_ENV=development, every host)
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/theodoretliu/split/internal/db"
	"github.com/theodoretliu/split/internal/server"
	"github.com/theodoretliu/split/internal/signedcookie"
	"github.com/theodoretliu/split/web"
)

// Used only when SPLIT_ENV=development, so local cookies never verify in production.
const devCookieSecret = "development-only-cookie-secret-do-not-use-in-production"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	port := getenv("PORT", "8080")
	dbPath := getenv("DATABASE_PATH", "data/development.sqlite")
	publicURL := getenv("PUBLIC_URL", "https://split.theodoretliu.com")
	mcpHost, ok := os.LookupEnv("MCP_HOST")
	if !ok && os.Getenv("SPLIT_ENV") != "development" {
		mcpHost = "mcp.split.theodoretliu.com"
	}
	secret := os.Getenv("COOKIE_SECRET")
	if secret == "" {
		if os.Getenv("SPLIT_ENV") != "development" {
			return errors.New("COOKIE_SECRET is not set (set SPLIT_ENV=development to use a throwaway local secret)")
		}
		secret = devCookieSecret
	}

	cookies, err := signedcookie.New([]byte(secret))
	if err != nil {
		return err
	}
	conn, err := db.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer conn.Close()

	// In development, read the built frontend from disk, so that a rebuilt MCP
	// App card (bin/dev rebuilds it) is served without rebuilding the server.
	static := web.Dist()
	if os.Getenv("SPLIT_ENV") == "development" {
		static = os.DirFS("web/dist")
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           server.New(conn, cookies, static, log, server.Options{PublicURL: publicURL, MCPHost: mcpHost}).Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "database", dbPath)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
