// Command runner-cache serves the providers of the OpenTofu and Terraform registries and the Nix binary cache of
// cache.nixos.org to the tf runs of a runner, and keeps what it fetched in a directory.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/meshcloud/building-block-runner/v2/cmd/runner-cache/internal/cache"
	"github.com/meshcloud/building-block-runner/v2/internal/build"
)

const (
	hedgeAfter      = 2 * time.Second
	shutdownTimeout = 30 * time.Second
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.ErrorContext(ctx, "the cache failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	flags := flag.NewFlagSet("runner-cache", flag.ContinueOnError)
	dir := flags.String("dir", "", "directory that holds the cached objects (required)")
	listen := flags.String("listen", ":8080", "address to serve on")
	maxSize := flags.String("max-size", "80%", "size limit of the stored objects, as a percentage of the volume of -dir or in bytes, such as 20Gi")
	maxAge := flags.Duration("max-age", 168*time.Hour, "removes an object that no request used for this long")
	listTTL := flags.Duration("list-ttl", time.Hour, "time a provider version list is served without asking its registry")
	if err := flags.Parse(os.Args[1:]); errors.Is(err, flag.ErrHelp) {
		return nil
	} else if err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("-dir is required")
	}
	if err := os.MkdirAll(*dir, 0o750); err != nil {
		return err
	}
	limit, err := cache.ParseMaxSize(*maxSize, *dir)
	if err != nil {
		return err
	}
	server, err := cache.New(cache.Config{
		Dir:        *dir,
		MaxSize:    limit,
		MaxAge:     *maxAge,
		ListTTL:    *listTTL,
		HedgeAfter: hedgeAfter,
		Registries: cache.PublicRegistries,
		NixCache:   cache.PublicNixCache,
	})
	if err != nil {
		return fmt.Errorf("open the cache in %s: %w", *dir, err)
	}

	go server.Prune(ctx)
	httpServer := &http.Server{Addr: *listen, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()
	slog.InfoContext(ctx, "serving the cache", "version", build.Version, "listen", *listen, "dir", *dir, "maxSizeBytes", limit, "maxAge", *maxAge, "listTtl", *listTTL)
	if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
