package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cli "github.com/meshcloud/meshstack-cli/client/http"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	zipName     = "terraform-provider-random_3.7.2_linux_amd64.zip"
	versionsURL = "/registry.opentofu.org/v1/providers/hashicorp/random/versions"
	downloadURL = "/registry.opentofu.org/v1/providers/hashicorp/random/3.7.2/download/linux/amd64"
)

// fakeRegistry serves one provider package like the providers.v1 API of a registry.
type fakeRegistry struct {
	*httptest.Server

	zip         []byte
	shasum      string
	failAPI     atomic.Bool
	zipDelay    time.Duration
	zipGate     chan struct{}
	zipRequests atomic.Int32
}

func newFakeRegistry(t *testing.T, zip []byte) *fakeRegistry {
	t.Helper()
	sum := sha256.Sum256(zip)
	registry := &fakeRegistry{zip: zip, shasum: hex.EncodeToString(sum[:])}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/providers/hashicorp/random/versions", func(w http.ResponseWriter, _ *http.Request) {
		if registry.failAPI.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"versions":[{"version":"3.7.2"}]}`)
	})
	mux.HandleFunc("GET /v1/providers/hashicorp/random/3.7.2/download/linux/amd64", func(w http.ResponseWriter, _ *http.Request) {
		if registry.failAPI.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.MarshalWrite(w, map[string]string{
			"filename":              zipName,
			"download_url":          "/files/" + zipName,
			"shasums_url":           "/files/SHA256SUMS",
			"shasums_signature_url": "/files/SHA256SUMS.sig",
			"shasum":                registry.shasum,
		})
	})
	mux.HandleFunc("GET /files/"+zipName, func(w http.ResponseWriter, r *http.Request) {
		registry.zipRequests.Add(1)
		if registry.zipGate != nil {
			<-registry.zipGate
		}
		select {
		case <-time.After(registry.zipDelay):
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(registry.zip)
	})
	mux.HandleFunc("GET /files/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, registry.shasum+"  "+zipName+"\n")
	})
	registry.Server = httptest.NewServer(mux)
	t.Cleanup(registry.Close)
	return registry
}

func newTestServer(t *testing.T, tofu, terraform *fakeRegistry, maxSize int64) (*Server, *httptest.Server) {
	t.Helper()
	server, err := New(Config{
		Dir:        t.TempDir(),
		MaxSize:    maxSize,
		MaxAge:     time.Hour,
		ListTTL:    time.Hour,
		HedgeAfter: 100 * time.Millisecond,
		Registries: map[string]string{
			"registry.opentofu.org": tofu.URL + "/v1/providers/",
			"registry.terraform.io": terraform.URL + "/v1/providers/",
		},
	})
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	return server, httpServer
}

var testClient = cli.NewClient(cli.UserAgent{GitHubRepo: "meshcloud/runner-cache", Version: "test"})

// get answers a failed response with its status, and a broken one with an error.
func get(t *testing.T, base, path string) (int, []byte, error) {
	t.Helper()
	target, err := url.Parse(base + path)
	require.NoError(t, err)
	body, err := cli.ReadAllBody(testClient.DoRequest(t.Context(), http.MethodGet, target, cli.Retryable(0)))
	if httpErr, ok := errors.AsType[cli.Error](err); ok {
		return httpErr.StatusCode, httpErr.ResponseBody, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, body, nil
}

// zipURLOf resolves the download_url of the cache's download JSON as tofu does.
func zipURLOf(t *testing.T, base string) string {
	t.Helper()
	status, body, err := get(t, base, downloadURL)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))
	var download struct {
		DownloadURL string `json:"download_url"`
	}
	require.NoError(t, json.Unmarshal(body, &download))
	document, err := url.Parse(base + downloadURL)
	require.NoError(t, err)
	ref, err := url.Parse(download.DownloadURL)
	require.NoError(t, err)
	return strings.TrimPrefix(document.ResolveReference(ref).String(), base)
}

func requests(server *Server, kind, result string) int {
	return int(testutil.ToFloat64(server.metrics.requests.WithLabelValues(kind, result)))
}

func Test_Provider_SecondDownload_IsAHit(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	server, cache := newTestServer(t, tofu, newFakeRegistry(t, []byte("other")), 1<<20)

	for range 2 {
		status, body, err := get(t, cache.URL, versionsURL)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
		assert.JSONEq(t, `{"versions":[{"version":"3.7.2"}]}`, string(body))
		zipPath := zipURLOf(t, cache.URL)
		assert.Equal(t, downloadURL+"/"+zipName, zipPath)
		_, zip, err := get(t, cache.URL, zipPath)
		require.NoError(t, err)
		assert.Equal(t, "the zip", string(zip))
		_, shasums, err := get(t, cache.URL, downloadURL+"/SHA256SUMS")
		require.NoError(t, err)
		assert.Contains(t, string(shasums), zipName)
	}

	assert.Equal(t, int32(1), tofu.zipRequests.Load())
	assert.Equal(t, 1, requests(server, kindProviderZip, resultHit))
	assert.Equal(t, 1, requests(server, kindProviderVersions, resultHit))
}

func Test_Provider_ZipWithAnotherHash_IsRejectedAndNotStored(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	tofu.zip = []byte("a changed zip")
	server, cache := newTestServer(t, tofu, newFakeRegistry(t, []byte("other")), 1<<20)
	zipPath := zipURLOf(t, cache.URL)

	for range 2 {
		status, _, err := get(t, cache.URL, zipPath)
		assert.True(t, err != nil || status == http.StatusBadGateway, "the client sees a failed or an incomplete response")
	}

	// Go's client repeats a GET whose connection closed before the response, so it may fetch more than twice.
	assert.GreaterOrEqual(t, tofu.zipRequests.Load(), int32(2))
	assert.False(t, server.store.Has("zips/"+tofu.shasum+".zip"))
}

func Test_Versions_WhenTheRegistryFails_ServesTheStaleList(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	server, cache := newTestServer(t, tofu, newFakeRegistry(t, []byte("other")), 1<<20)
	server.cfg.ListTTL = 0
	_, _, err := get(t, cache.URL, versionsURL)
	require.NoError(t, err)
	tofu.failAPI.Store(true)

	status, body, err := get(t, cache.URL, versionsURL)

	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"versions":[{"version":"3.7.2"}]}`, string(body))
	assert.Equal(t, 1, requests(server, kindProviderVersions, resultStale))
}

func Test_Provider_WhenTheRegistryFailsWithoutCopy_TakesTheOtherRegistry(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	tofu.failAPI.Store(true)
	terraform := newFakeRegistry(t, []byte("the zip"))
	_, cache := newTestServer(t, tofu, terraform, 1<<20)

	status, _, err := get(t, cache.URL, versionsURL)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, status)
	_, zip, err := get(t, cache.URL, zipURLOf(t, cache.URL))
	require.NoError(t, err)

	assert.Equal(t, "the zip", string(zip))
	assert.Equal(t, int32(1), terraform.zipRequests.Load())
}

func Test_Zip_WhoseRegistryIsSlow_ComesFromTheOtherRegistry(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	tofu.zipDelay = time.Minute
	terraform := newFakeRegistry(t, []byte("the zip"))
	_, cache := newTestServer(t, tofu, terraform, 1<<20)
	zipPath := zipURLOf(t, cache.URL)

	start := time.Now()
	_, zip, err := get(t, cache.URL, zipPath)

	require.NoError(t, err)
	assert.Equal(t, "the zip", string(zip))
	assert.Less(t, time.Since(start), 10*time.Second)
	assert.Equal(t, int32(1), terraform.zipRequests.Load())
}

func Test_Zip_OfTheOtherRegistryWithAnotherShasum_IsNotRaced(t *testing.T) {
	tofu := newFakeRegistry(t, []byte("the zip"))
	tofu.zipDelay = 500 * time.Millisecond
	terraform := newFakeRegistry(t, []byte("another build"))
	_, cache := newTestServer(t, tofu, terraform, 1<<20)

	_, zip, err := get(t, cache.URL, zipURLOf(t, cache.URL))

	require.NoError(t, err)
	assert.Equal(t, "the zip", string(zip))
	assert.Zero(t, terraform.zipRequests.Load())
}

func Test_Zip_ConcurrentRequests_ShareOneFetch(t *testing.T) {
	tofu := newFakeRegistry(t, []byte(strings.Repeat("z", 200_000)))
	tofu.zipGate = make(chan struct{})
	terraform := newFakeRegistry(t, []byte("other"))
	server, cache := newTestServer(t, tofu, terraform, 1<<20)
	server.cfg.HedgeAfter = time.Minute
	zipPath := zipURLOf(t, cache.URL)

	var wg sync.WaitGroup
	zips := make([][]byte, 5)
	for i := range zips {
		wg.Go(func() {
			_, zip, err := get(t, cache.URL, zipPath)
			assert.NoError(t, err)
			zips[i] = zip
		})
	}
	require.Eventually(t, func() bool { return readersOfFill(server) == len(zips) }, 5*time.Second, 10*time.Millisecond)
	close(tofu.zipGate)
	wg.Wait()

	assert.Equal(t, int32(1), tofu.zipRequests.Load())
	for _, zip := range zips {
		assert.Equal(t, tofu.zip, zip)
	}
}

func readersOfFill(server *Server) int {
	server.mu.Lock()
	defer server.mu.Unlock()
	for _, f := range server.fills {
		f.mu.Lock()
		readers := f.refs - 1
		f.mu.Unlock()
		return readers
	}
	return 0
}

func Test_Zip_LargerThanTheStore_IsServedButNotStored(t *testing.T) {
	tofu := newFakeRegistry(t, []byte(strings.Repeat("z", 4096)))
	server, cache := newTestServer(t, tofu, newFakeRegistry(t, []byte("other")), 2048)
	zipPath := zipURLOf(t, cache.URL)

	for range 2 {
		_, zip, err := get(t, cache.URL, zipPath)
		require.NoError(t, err)
		assert.Equal(t, tofu.zip, zip)
	}

	assert.Equal(t, int32(2), tofu.zipRequests.Load())
	assert.False(t, server.store.Has("zips/"+tofu.shasum+".zip"))
}

func Test_Narinfo_ThatUpstreamLacks_IsAskedForAgain(t *testing.T) {
	var narinfoRequests atomic.Int32
	nix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		narinfoRequests.Add(1)
		http.NotFound(w, nil)
	}))
	t.Cleanup(nix.Close)
	server, cache := newTestServer(t, newFakeRegistry(t, nil), newFakeRegistry(t, nil), 1<<20)
	server.cfg.NixCache = nix.URL

	for range 2 {
		status, _, err := get(t, cache.URL, "/nix/0123456789abcdfghijklmnpqrsvwxyz.narinfo")
		require.NoError(t, err)
		assert.Equal(t, http.StatusNotFound, status)
	}

	assert.Equal(t, int32(2), narinfoRequests.Load())
}

func Test_Nar_IsStoredAndServedFromTheStore(t *testing.T) {
	var narRequests atomic.Int32
	nix := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nar/abc.nar.xz" {
			http.NotFound(w, r)
			return
		}
		narRequests.Add(1)
		_, _ = io.WriteString(w, "nar content")
	}))
	t.Cleanup(nix.Close)
	server, cache := newTestServer(t, newFakeRegistry(t, nil), newFakeRegistry(t, nil), 1<<20)
	server.cfg.NixCache = nix.URL

	for range 2 {
		_, nar, err := get(t, cache.URL, "/nix/nar/abc.nar.xz")
		require.NoError(t, err)
		assert.Equal(t, "nar content", string(nar))
	}

	assert.Equal(t, int32(1), narRequests.Load())
}
