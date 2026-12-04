// Package cache serves the provider registry protocol of the OpenTofu and Terraform registries and a Nix binary cache,
// and keeps what it fetched upstream on disk.
package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	cli "github.com/meshcloud/meshstack-cli/client/http"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/singleflight"

	"github.com/meshcloud/building-block-runner/v2/internal/build"
)

const (
	smallObjectLimit = 16 << 20
	smallFetchLimit  = time.Minute
	fetchLimit       = 30 * time.Minute
	pruneInterval    = time.Hour
)

// PublicRegistries maps the registry hosts to their providers.v1 base URL.
var PublicRegistries = map[string]string{
	"registry.opentofu.org": "https://registry.opentofu.org/v1/providers/",
	"registry.terraform.io": "https://registry.terraform.io/v1/providers/",
}

const PublicNixCache = "https://cache.nixos.org/"

type Config struct {
	Dir     string
	MaxSize int64
	MaxAge  time.Duration
	ListTTL time.Duration
	// HedgeAfter is the wait for the first byte of a provider zip before the other registry is asked too.
	HedgeAfter time.Duration
	Registries map[string]string
	NixCache   string
}

type Server struct {
	cfg     Config
	store   *Store
	metrics *metrics
	client  cli.Client
	small   singleflight.Group

	mu    sync.Mutex
	fills map[string]*fill
	fresh map[string]time.Time
}

func New(cfg Config) (*Server, error) {
	m := newMetrics()
	store, err := OpenStore(cfg.Dir, cfg.MaxSize, m)
	if err != nil {
		return nil, err
	}
	return &Server{
		cfg:     cfg,
		store:   store,
		metrics: m,
		client:  cli.NewClient(cli.UserAgent{GitHubRepo: "meshcloud/runner-cache", Version: build.Version}),
		fills:   map[string]*fill{},
		fresh:   map[string]time.Time{},
	}, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.metrics.registry, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /{registry}/v1/providers/{namespace}/{type}/versions", s.serveVersions)
	mux.HandleFunc("GET /{registry}/v1/providers/{namespace}/{type}/{version}/download/{os}/{arch}", s.serveDownload)
	mux.HandleFunc("GET /{registry}/v1/providers/{namespace}/{type}/{version}/download/{os}/{arch}/{file}", s.serveDownloadFile)
	mux.HandleFunc("GET /nix/nix-cache-info", s.serveNixCacheInfo)
	mux.HandleFunc("GET /nix/{file}", s.serveNarinfo)
	mux.HandleFunc("GET /nix/nar/{file}", s.serveNar)
	return mux
}

// Prune removes the objects unused for MaxAge, now and every hour until ctx ends.
func (s *Server) Prune(ctx context.Context) {
	for {
		s.store.PruneUnusedSince(ctx, time.Now().Add(-s.cfg.MaxAge))
		select {
		case <-ctx.Done():
			return
		case <-time.After(pruneInterval):
		}
	}
}

var segment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// pathValues rejects a path value that could leave its directory in the store.
func pathValues(r *http.Request, names ...string) ([]string, bool) {
	values := make([]string, 0, len(names))
	for _, name := range names {
		value := r.PathValue(name)
		if !segment.MatchString(value) {
			return nil, false
		}
		values = append(values, value)
	}
	return values, true
}

func isNotFound(err error) bool {
	httpErr, ok := errors.AsType[cli.Error](err)
	return ok && httpErr.StatusCode == http.StatusNotFound
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if isNotFound(err) {
		http.NotFound(w, r)
		return
	}
	slog.WarnContext(r.Context(), "serving from the cache failed", "path", r.URL.Path, "error", err)
	http.Error(w, err.Error(), http.StatusBadGateway)
}

// open sends no retries, as tofu gives up on a registry request after about 10 seconds; the stale copy, the other
// registry and the hedged race react faster.
func (s *Server) open(ctx context.Context, rawURL string) (io.ReadCloser, int64, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, 0, err
	}
	var header http.Header
	body, err := s.client.DoRequest(ctx, http.MethodGet, parsed, cli.Retryable(0), cli.WithCapturedResponseHeader(&header))
	if err != nil {
		return nil, 0, err
	}
	size, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64)
	if err != nil {
		size = -1
	}
	return body, size, nil
}

// readStored returns a stored object and marks it as used.
func (s *Server) readStored(ctx context.Context, key string) ([]byte, bool) {
	file, release, ok := s.store.Open(ctx, key)
	if !ok {
		return nil, false
	}
	defer release()
	defer func() { _ = file.Close() }()
	content, err := io.ReadAll(file)
	return content, err == nil
}

// fetchSmall fetches an object that fits in memory once for all concurrent callers, and stores it when validate
// accepts it.
func (s *Server) fetchSmall(ctx context.Context, key, url string, validate func([]byte) error) ([]byte, error) {
	content, err, _ := s.small.Do(key, func() (any, error) {
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), smallFetchLimit)
		defer cancel()
		body, _, err := s.open(fetchCtx, url)
		if err != nil {
			return nil, err
		}
		defer func() { _ = body.Close() }()
		content, err := io.ReadAll(io.LimitReader(body, smallObjectLimit+1))
		if err != nil {
			return nil, err
		}
		if len(content) > smallObjectLimit {
			return nil, fmt.Errorf("GET %s: more than %d bytes", url, smallObjectLimit)
		}
		if err := validate(content); err != nil {
			return nil, fmt.Errorf("GET %s: %w", url, err)
		}
		s.storeSmall(fetchCtx, key, content)
		return content, nil
	})
	if err != nil {
		return nil, err
	}
	bytes, _ := content.([]byte)
	return bytes, nil
}

func (s *Server) storeSmall(ctx context.Context, key string, content []byte) {
	tmp, err := s.store.TempFile()
	if err != nil {
		slog.WarnContext(ctx, "storing a cached object failed", "key", key, "error", err)
		return
	}
	_, err = tmp.Write(content)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		slog.WarnContext(ctx, "storing a cached object failed", "key", key, "error", err)
		return
	}
	s.store.Put(ctx, tmp.Name(), key, int64(len(content)))
}

// serveStored serves a stored object with http.ServeContent, which lets Go send the file with sendfile.
func (s *Server) serveStored(w http.ResponseWriter, r *http.Request, key, contentType string) bool {
	file, release, ok := s.store.Open(r.Context(), key)
	if !ok {
		return false
	}
	defer release()
	defer func() { _ = file.Close() }()
	w.Header().Set("Content-Type", contentType)
	http.ServeContent(w, r, "", time.Time{}, file)
	return true
}

// stream serves a stored object, or fetches it once for all concurrent requests and serves it as it arrives.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, req *served, key, contentType string, fetch fetchFunc) {
	if s.serveStored(w, r, key, contentType) {
		req.result = resultHit
		return
	}
	f, err := s.join(r.Context(), key, fetch)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer f.release()
	size, err := f.awaitStart(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if err := f.copyTo(r.Context(), w); err != nil {
		slog.WarnContext(r.Context(), "streaming from upstream failed", "path", r.URL.Path, "error", err)
		// Aborting tells the client that the body is incomplete, also when it has no Content-Length.
		panic(http.ErrAbortHandler)
	}
	req.result = resultMiss
}

// join returns the running fill of key, or starts one. The caller releases it.
func (s *Server) join(ctx context.Context, key string, fetch fetchFunc) (*fill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.fills[key]; ok {
		f.acquire()
		return f, nil
	}
	tmp, err := s.store.TempFile()
	if err != nil {
		return nil, err
	}
	f := newFill(tmp)
	f.acquire()
	s.fills[key] = f
	go s.run(context.WithoutCancel(ctx), key, f, fetch)
	return f, nil
}

// run fetches for every reader of f, so a reader that leaves does not cancel it.
func (s *Server) run(ctx context.Context, key string, f *fill, fetch fetchFunc) {
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	err := fetch(ctx, f.start, f)
	if err == nil {
		f.mu.Lock()
		size := f.written
		f.mu.Unlock()
		s.store.Put(ctx, f.file.Name(), key, size)
	} else {
		slog.WarnContext(ctx, "fetching from upstream failed", "key", key, "error", err)
		_ = os.Remove(f.file.Name())
	}
	s.mu.Lock()
	delete(s.fills, key)
	s.mu.Unlock()
	f.finish(err)
}

// other is the registry that mirrors registry.
func (s *Server) other(registry string) (string, bool) {
	for _, host := range slices.Sorted(maps.Keys(s.cfg.Registries)) {
		if host != registry {
			return host, true
		}
	}
	return "", false
}

func (s *Server) isFresh(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	fetched, ok := s.fresh[key]
	return ok && time.Since(fetched) < s.cfg.ListTTL
}

func (s *Server) markFresh(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fresh[key] = time.Now()
}
