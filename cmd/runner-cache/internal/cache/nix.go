package cache

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
)

// nixCacheInfo puts the cache before cache.nixos.org, whose priority is 40.
const nixCacheInfo = "StoreDir: /nix/store\nWantMassQuery: 1\nPriority: 30\n"

const narinfoContentType = "text/x-nix-narinfo"

func (s *Server) nixURL(file ...string) (string, error) {
	base, err := url.Parse(s.cfg.NixCache)
	if err != nil {
		return "", err
	}
	return base.JoinPath(file...).String(), nil
}

func (s *Server) serveNixCacheInfo(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/x-nix-cache-info")
	_, _ = io.WriteString(w, nixCacheInfo)
}

// serveNarinfo stores a narinfo and asks upstream again for every narinfo it lacks, so a path that upstream gains
// later is found.
func (s *Server) serveNarinfo(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if !segment.MatchString(file) || !strings.HasSuffix(file, ".narinfo") {
		http.NotFound(w, r)
		return
	}
	req := s.metrics.serve(kindNix)
	defer req.done()
	key := path.Join("nix", file)
	if s.serveStored(w, r, key, narinfoContentType) {
		req.result = resultHit
		return
	}
	upstream, err := s.nixURL(file)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	content, err := s.fetchSmall(r.Context(), key, upstream, func(content []byte) error {
		if !strings.HasPrefix(string(content), "StorePath: ") {
			return errors.New("no narinfo")
		}
		return nil
	})
	if isNotFound(err) {
		req.result = resultMiss
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", narinfoContentType)
	_, _ = w.Write(content)
	req.result = resultMiss
}

// serveNar stores a NAR only when it arrived whole. Nix checks its hash against the signed narinfo itself.
func (s *Server) serveNar(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if !segment.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	req := s.metrics.serve(kindNix)
	defer req.done()
	upstream, err := s.nixURL("nar", file)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.stream(w, r, req, path.Join("nix", "nar", file), "application/x-nix-nar", func(ctx context.Context, start func(int64), dst io.Writer) error {
		body, size, err := s.open(ctx, upstream)
		if err != nil {
			return err
		}
		defer func() { _ = body.Close() }()
		start(size)
		written, err := io.Copy(dst, body)
		if err != nil {
			return err
		}
		if size >= 0 && written != size {
			return fmt.Errorf("GET %s: got %d of %d bytes", upstream, written, size)
		}
		return nil
	})
}
