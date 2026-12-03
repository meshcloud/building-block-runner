package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"

	cli "github.com/meshcloud/meshstack-cli/client/http"
)

const (
	shasumsFile          = "SHA256SUMS"
	shasumsSignatureFile = "SHA256SUMS.sig"
)

type provider struct {
	registry, namespace, name string
}

func (p provider) key(file string) string {
	return path.Join("providers", p.registry, p.namespace, p.name, file)
}

func (p provider) in(registry string) provider {
	p.registry = registry
	return p
}

// platformPackage is the package of a provider version for one os and arch.
type platformPackage struct {
	provider

	version, os, arch string
}

func (p platformPackage) in(registry string) platformPackage {
	p.provider = p.provider.in(registry)
	return p
}

func (p platformPackage) downloadKey() string {
	return p.key(path.Join(p.version, p.os+"_"+p.arch+".json"))
}

func (p platformPackage) versionKey(file string) string {
	return p.key(path.Join(p.version, file))
}

type downloadInfo struct {
	Filename            string `json:"filename"`
	DownloadURL         string `json:"download_url"`
	ShasumsURL          string `json:"shasums_url"`
	ShasumsSignatureURL string `json:"shasums_signature_url"`
	Shasum              string `json:"shasum"`

	// source is the URL of the download JSON, against which the other URLs resolve.
	source   *url.URL
	registry string
}

func (info downloadInfo) resolve(ref string) (string, error) {
	parsed, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return info.source.ResolveReference(parsed).String(), nil
}

func parseDownloadInfo(content []byte, source *url.URL) (downloadInfo, error) {
	var info downloadInfo
	if err := json.Unmarshal(content, &info); err != nil {
		return downloadInfo{}, err
	}
	if _, err := hex.DecodeString(info.Shasum); err != nil || len(info.Shasum) != sha256.Size*2 {
		return downloadInfo{}, fmt.Errorf("the download has no valid shasum: %q", info.Shasum)
	}
	if info.DownloadURL == "" || info.Filename == "" || path.Base(info.Filename) != info.Filename {
		return downloadInfo{}, errors.New("the download has no download_url or no plain filename")
	}
	info.source = source
	return info, nil
}

func (s *Server) providerURL(p provider, elem ...string) (*url.URL, error) {
	base, ok := s.cfg.Registries[p.registry]
	if !ok {
		return nil, cli.Error{Url: p.registry, StatusCode: http.StatusNotFound}
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	return parsed.JoinPath(append([]string{p.namespace, p.name}, elem...)...), nil
}

func requestedProvider(r *http.Request) (provider, bool) {
	values, ok := pathValues(r, "registry", "namespace", "type")
	if !ok {
		return provider{}, false
	}
	return provider{registry: values[0], namespace: values[1], name: values[2]}, true
}

func requestedPackage(r *http.Request) (platformPackage, bool) {
	p, ok := requestedProvider(r)
	values, valid := pathValues(r, "version", "os", "arch")
	if !ok || !valid {
		return platformPackage{}, false
	}
	return platformPackage{provider: p, version: values[0], os: values[1], arch: values[2]}, true
}

func (s *Server) serveVersions(w http.ResponseWriter, r *http.Request) {
	p, ok := requestedProvider(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	req := s.metrics.serve(kindProviderVersions)
	defer req.done()
	content, result, err := s.versions(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(content)
	req.result = result
}

// versions takes the list of the requested registry, its stored copy when the registry fails, and else the list of
// the other registry.
func (s *Server) versions(ctx context.Context, p provider) ([]byte, string, error) {
	content, result, err := s.registryVersions(ctx, p)
	if err == nil {
		return content, result, nil
	}
	other, ok := s.other(p.registry)
	if !ok {
		return nil, "", err
	}
	content, result, otherErr := s.registryVersions(ctx, p.in(other))
	if otherErr != nil {
		return nil, "", errors.Join(err, otherErr)
	}
	slog.WarnContext(ctx, "serving the versions of the other registry", "provider", p.key(""), "registry", other, "error", err)
	return content, result, nil
}

func (s *Server) registryVersions(ctx context.Context, p provider) ([]byte, string, error) {
	key := p.key("versions.json")
	if s.isFresh(key) {
		if content, ok := s.readStored(ctx, key); ok {
			return content, resultHit, nil
		}
	}
	upstream, err := s.providerURL(p, "versions")
	if err != nil {
		return nil, "", err
	}
	content, err := s.fetchSmall(ctx, key, upstream.String(), func(content []byte) error {
		var list struct {
			Versions []jsontext.Value `json:"versions"`
		}
		return json.Unmarshal(content, &list)
	})
	if err == nil {
		s.markFresh(key)
		return content, resultMiss, nil
	}
	if content, ok := s.readStored(ctx, key); ok {
		slog.WarnContext(ctx, "serving a stale version list, as the registry failed", "key", key, "error", err)
		return content, resultStale, nil
	}
	return nil, "", err
}

func (s *Server) serveDownload(w http.ResponseWriter, r *http.Request) {
	p, ok := requestedPackage(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	req := s.metrics.serve(kindProviderDownload)
	defer req.done()
	content, _, result, err := s.download(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var document map[string]any
	if unmarshalErr := json.Unmarshal(content, &document); unmarshalErr != nil {
		s.fail(w, r, unmarshalErr)
		return
	}
	// Relative to the URL of this document, so the cache needs not know the address its clients use.
	filename, _ := document["filename"].(string)
	document["download_url"] = path.Join(p.arch, filename)
	document["shasums_url"] = path.Join(p.arch, shasumsFile)
	document["shasums_signature_url"] = path.Join(p.arch, shasumsSignatureFile)
	rewritten, err := json.Marshal(document)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(rewritten)
	req.result = result
}

// download takes the download JSON of the requested registry, and else that of the other registry.
func (s *Server) download(ctx context.Context, p platformPackage) ([]byte, downloadInfo, string, error) {
	content, info, result, err := s.registryDownload(ctx, p)
	if err == nil {
		return content, info, result, nil
	}
	other, ok := s.other(p.registry)
	if !ok {
		return nil, downloadInfo{}, "", err
	}
	content, info, result, otherErr := s.registryDownload(ctx, p.in(other))
	if otherErr != nil {
		return nil, downloadInfo{}, "", errors.Join(err, otherErr)
	}
	slog.WarnContext(ctx, "serving the download of the other registry", "package", p.downloadKey(), "registry", other, "error", err)
	return content, info, result, nil
}

func (s *Server) registryDownload(ctx context.Context, p platformPackage) ([]byte, downloadInfo, string, error) {
	upstream, err := s.providerURL(p.provider, p.version, "download", p.os, p.arch)
	if err != nil {
		return nil, downloadInfo{}, "", err
	}
	key := p.downloadKey()
	if content, ok := s.readStored(ctx, key); ok {
		info, parseErr := parseDownloadInfo(content, upstream)
		info.registry = p.registry
		return content, info, resultHit, parseErr
	}
	content, err := s.fetchSmall(ctx, key, upstream.String(), func(content []byte) error {
		_, parseErr := parseDownloadInfo(content, upstream)
		return parseErr
	})
	if err != nil {
		return nil, downloadInfo{}, "", err
	}
	info, err := parseDownloadInfo(content, upstream)
	info.registry = p.registry
	return content, info, resultMiss, err
}

func (s *Server) serveDownloadFile(w http.ResponseWriter, r *http.Request) {
	p, ok := requestedPackage(r)
	file := r.PathValue("file")
	if !ok || !segment.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	isShasums := file == shasumsFile || file == shasumsSignatureFile
	req := s.metrics.serve(kindProviderZip)
	if isShasums {
		req.kind = kindProviderDownload
	}
	defer req.done()
	_, info, _, err := s.download(r.Context(), p)
	switch {
	case err != nil:
		s.fail(w, r, err)
	case isShasums:
		s.serveShasums(w, r, req, p, info, file)
	case file == info.Filename:
		s.serveZip(w, r, req, p, info)
	default:
		http.NotFound(w, r)
	}
}

// serveShasums serves the files that tofu checks against the signing keys of the download JSON, so they come from the
// registry of that JSON.
func (s *Server) serveShasums(w http.ResponseWriter, r *http.Request, req *served, p platformPackage, info downloadInfo, file string) {
	ref := info.ShasumsURL
	if file == shasumsSignatureFile {
		ref = info.ShasumsSignatureURL
	}
	upstream, err := info.resolve(ref)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	key := p.in(info.registry).versionKey(file)
	if s.serveStored(w, r, key, "text/plain") {
		req.result = resultHit
		return
	}
	content, err := s.fetchSmall(r.Context(), key, upstream, func([]byte) error { return nil })
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, _ = w.Write(content)
	req.result = resultMiss
}

// serveZip streams the zip of the first registry that sends a byte. A zip whose hash differs from the shasum of the
// download JSON is not stored, and its client gets an aborted response.
func (s *Server) serveZip(w http.ResponseWriter, r *http.Request, req *served, p platformPackage, info downloadInfo) {
	key := path.Join("zips", info.Shasum+".zip")
	s.stream(w, r, req, key, "application/zip", func(ctx context.Context, start func(int64), dst io.Writer) error {
		primary, err := info.resolve(info.DownloadURL)
		if err != nil {
			return err
		}
		sources := []source{func(ctx context.Context) (io.ReadCloser, int64, error) { return s.open(ctx, primary) }}
		if other, ok := s.other(info.registry); ok {
			sources = append(sources, s.mirrorZip(p.in(other), info.Shasum))
		}
		body, size, err := race(ctx, s.cfg.HedgeAfter, sources...)
		if err != nil {
			return err
		}
		defer func() { _ = body.Close() }()
		start(size)
		hash := sha256.New()
		if _, err := io.Copy(io.MultiWriter(dst, hash), body); err != nil {
			return err
		}
		if got := hex.EncodeToString(hash.Sum(nil)); got != info.Shasum {
			return fmt.Errorf("the zip of %s has the sha256 %s, its download names %s", p.downloadKey(), got, info.Shasum)
		}
		return nil
	})
}

// mirrorZip opens the zip of the other registry, when its download JSON names the same shasum.
func (s *Server) mirrorZip(p platformPackage, shasum string) source {
	return func(ctx context.Context) (io.ReadCloser, int64, error) {
		_, info, _, err := s.registryDownload(ctx, p)
		if err != nil {
			return nil, 0, err
		}
		if info.Shasum != shasum {
			return nil, 0, fmt.Errorf("the zip of %s has another shasum", p.downloadKey())
		}
		zipURL, err := info.resolve(info.DownloadURL)
		if err != nil {
			return nil, 0, err
		}
		return s.open(ctx, zipURL)
	}
}
