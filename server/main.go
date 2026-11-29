// snip is a small URL shortener with click statistics, backed by PostgreSQL.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func main() {
	if err := run(); err != nil {
		slog.Error("snip stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	dbURL := env("SNIP_DATABASE_URL", "")
	if dbURL == "" {
		return errors.New("SNIP_DATABASE_URL is not set (e.g. postgres://snip@localhost:5433/snip)")
	}
	addr := env("SNIP_ADDR", "127.0.0.1:8080")

	salt := []byte(env("SNIP_SALT", ""))
	if len(salt) == 0 {
		// Without a fixed salt, visitor counts restart after every restart of the server.
		salt = make([]byte, 32)
		_, _ = rand.Read(salt)
		slog.Warn("SNIP_SALT not set, using a random one")
	}

	token := env("SNIP_TOKEN", "")
	if token == "" {
		slog.Warn("SNIP_TOKEN not set, the API is open to anyone who can reach " + addr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		return errors.New("can't connect to the database: " + err.Error())
	}
	if err := migrate(ctx, pool); err != nil {
		return err
	}

	srv := &Server{
		store:      &PgStore{pool: pool},
		token:      token,
		salt:       salt,
		baseURL:    strings.TrimRight(env("SNIP_BASE_URL", "http://"+addr), "/"),
		trustProxy: env("SNIP_TRUST_PROXY", "") == "1",
		now:        time.Now,
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           logRequests(srv.Routes()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("snip is running", "addr", "http://"+addr)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func logRequests(next http.Handler) http.Handler {
	if os.Getenv("SNIP_LOG_REQUESTS") != "1" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	})
}
