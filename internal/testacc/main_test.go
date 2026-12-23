package testacc

import (
	"context"
	"embed"
	"encoding/json/v2"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/meshcloud/meshstack-cli/client/http"
	"github.com/meshcloud/meshstack-cli/pkg/auth"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/harness"
)

const (
	envTestAcc = "BUILDING_BLOCK_RUNNER_TEST_ACC"
	envKeep    = "RUNNER_TESTACC_KEEP"
	envOn      = "1"

	envEndpoint = "MESHSTACK_ENDPOINT"

	moduleRoot       = "../.."
	providerCheckout = "../../../terraform-provider-meshstack"
)

//go:embed testdata testdata/*/buildingblock/.terraform.lock.hcl testdata/*/*/buildingblock/.terraform.lock.hcl
var testdata embed.FS

// suite is nil while the acceptance tests are off.
var suite *harness.Suite

var stopCache = func() {}

func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv(envTestAcc) != envOn {
		os.Exit(m.Run())
	}
	// meshfed-api takes a second DB connection for the first claim of a new API key, and its pool has 15.
	if err := flag.Set("test.parallel", "8"); err != nil {
		panic(err)
	}
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	dir, err := os.MkdirTemp("", "runner-testacc-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	ctx := context.Background() //nolint:forbidigo // TestMain has no testing.T to take a context from
	s, err := setUpSuite(ctx, dir)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "setting up the acceptance tests failed:", err)
		return 1
	}
	suite = &s
	code := m.Run()
	stopCache()
	reportCoverage(ctx, s.CoverDir, dir)
	if s.Keep {
		_, _ = fmt.Fprintln(os.Stderr, "kept the suite dir", dir)
		return code
	}
	_ = os.RemoveAll(dir)
	return code
}

func requireSuite(t *testing.T) harness.Suite {
	t.Helper()
	if suite == nil {
		t.Skipf("acceptance tests are off. Bring up the local dev stack of ../meshfed-release, export its values with `set -a; . ../.env-testacc-building-block-runner; set +a`, and run `go test ./internal/testacc/ -run TestAcc` with %s=%s", envTestAcc, envOn)
	}
	return *suite
}

// caseFiles is the testdata folder named by the test, TestAccStalePlan reads testdata/staleplan.
func caseFiles(t *testing.T) fs.FS {
	t.Helper()
	testName, _, _ := strings.Cut(t.Name(), "/")
	return testdataDir(t, strings.ToLower(strings.TrimPrefix(testName, "TestAcc")))
}

func caseModule(t *testing.T) fs.FS {
	t.Helper()
	module, err := fs.Sub(caseFiles(t), "buildingblock")
	require.NoError(t, err)
	return module
}

// tfblockBootstrap is the bootstrap that the cases with a module only borrow.
func tfblockBootstrap(t *testing.T) fs.FS {
	t.Helper()
	return testdataDir(t, "tfblock/bootstrap")
}

func testdataDir(t *testing.T, dir string) fs.FS {
	t.Helper()
	files, err := fs.Sub(testdata, "testdata/"+dir)
	require.NoError(t, err)
	_, err = fs.Stat(files, ".")
	require.NoErrorf(t, err, "testdata/%s", dir)
	return files
}

func setUpSuite(ctx context.Context, dir string) (s harness.Suite, err error) {
	s.Keep = os.Getenv(envKeep) == envOn
	if s.Endpoint, err = loopbackEndpoint(ctx); err != nil {
		return s, err
	}
	if s.Api, err = harnessClient(ctx, dir); err != nil {
		return s, err
	}
	if s.RunnerBinary, err = buildRunner(ctx, dir); err != nil {
		return s, err
	}
	s.CoverDir = coverDir(dir)
	if err = os.MkdirAll(s.CoverDir, 0o750); err != nil {
		return s, err
	}
	if s.TofuVersion, err = tofuOnPath(ctx); err != nil {
		return s, err
	}
	s.CacheLog = filepath.Join(dir, "runner-cache.log")
	if s.CacheEndpoint, stopCache, err = startCache(ctx, dir, s.CacheLog); err != nil {
		return s, err
	}
	s.TofuCliConfig, err = devOverrideProvider(ctx, dir)
	return s, err
}

// loopbackEndpoint refuses a remote meshStack, because the tests write objects.
func loopbackEndpoint(ctx context.Context) (string, error) {
	endpoint := strings.TrimSuffix(os.Getenv(envEndpoint), "/")
	endpointUrl, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	if !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, endpointUrl.Hostname()) {
		return "", fmt.Errorf("%s=%q does not name a loopback address", envEndpoint, endpoint)
	}
	if err := http.IgnoreResponse(executor.NewHttpClient().DoRequest(ctx, http.MethodGet, endpointUrl.JoinPath("mesh", "info"))); err != nil {
		return "", fmt.Errorf("%s is not answering, bring the local dev stack up first: %w", endpoint, err)
	}
	return endpoint, nil
}

// harnessClient authenticates with the MESHSTACK_* environment, which the provider in tofu reads too.
func harnessClient(ctx context.Context, dir string) (client.Client, error) {
	// An own config dir keeps a developer's meshStack CLI profiles out of the resolution.
	if err := os.Setenv("MESHSTACK_CONFIG_DIR", filepath.Join(dir, "meshstack-config")); err != nil {
		return client.Client{}, err
	}
	if err := os.Setenv("MESHSTACK_SKIP_VERSION_CHECK", "1"); err != nil {
		return client.Client{}, err
	}
	return auth.ResolveClient(ctx, auth.ResolveClientOptions{GitHubRepo: "meshcloud/building-block-runner", Version: "testacc"})
}

func buildRunner(ctx context.Context, dir string) (string, error) {
	binary := filepath.Join(dir, "runner")
	build := exec.CommandContext(ctx, "go", "build", "-cover", "-coverpkg=./...", "-o", binary, "./cmd/runner")
	build.Dir = moduleRoot
	if output, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the runner: %w\n%s", err, output)
	}
	return binary, nil
}

// startCache runs the runner-cache of this checkout, so the suite tests its nginx config.
func startCache(ctx context.Context, dir, logFile string) (endpoint string, stop func(), err error) {
	if _, err = exec.LookPath("nginx"); err != nil {
		return "", nil, fmt.Errorf("find the nginx of the dev shell: %w", err)
	}
	binary := filepath.Join(moduleRoot, "cache", "runner-cache.sh")
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	address := listener.Addr().String()
	_ = listener.Close()
	cache := exec.CommandContext(context.WithoutCancel(ctx), binary)
	cache.Env = append(os.Environ(), "TMPDIR="+dir, "RUNNER_CACHE_DIR="+filepath.Join(dir, "cache"), "RUNNER_CACHE_LISTEN="+address, "RUNNER_CACHE_MAX_SIZE=1g")
	log, err := os.Create(logFile)
	if err != nil {
		return "", nil, err
	}
	cache.Stdout, cache.Stderr = log, log
	if err = cache.Start(); err != nil {
		_ = log.Close()
		return "", nil, err
	}
	stopCache := func() {
		_ = cache.Process.Signal(syscall.SIGTERM)
		_ = cache.Wait()
		_ = log.Close()
	}
	defer func() {
		if err != nil {
			stopCache()
		}
	}()
	endpoint = "http://" + address
	healthz, err := url.Parse(endpoint + "/healthz")
	if err != nil {
		return "", nil, err
	}
	for range 50 {
		if http.IgnoreResponse(executor.NewHttpClient().DoRequest(ctx, http.MethodGet, healthz)) == nil {
			return endpoint, stopCache, nil
		}
		<-time.After(100 * time.Millisecond)
	}
	return "", nil, fmt.Errorf("the runner-cache on %s did not answer", address)
}

// coverDir is the one `go test -args -test.gocoverdir` names, so that the runners' coverage joins the run's.
func coverDir(dir string) string {
	if gocoverdir := flag.Lookup("test.gocoverdir"); gocoverdir != nil && gocoverdir.Value.String() != "" {
		return gocoverdir.Value.String()
	}
	return filepath.Join(dir, "cover")
}

// tofuOnPath gives the version of the tofu on PATH, which the runners then take without a download.
func tofuOnPath(ctx context.Context) (string, error) {
	output, err := exec.CommandContext(ctx, "tofu", "version", "-json").Output()
	if err != nil {
		return "", fmt.Errorf("the tests need tofu on PATH, run them in the dev shell: %w", err)
	}
	var tofuVersion struct {
		TerraformVersion string `json:"terraform_version"`
	}
	if err := json.Unmarshal(output, &tofuVersion); err != nil {
		return "", fmt.Errorf("read tofu version -json: %w", err)
	}
	return tofuVersion.TerraformVersion, nil
}

func devOverrideProvider(ctx context.Context, dir string) (string, error) {
	if !exists(providerCheckout) {
		_, _ = fmt.Fprintln(os.Stderr, "no checkout at", providerCheckout, "so tofu takes the meshStack provider from the registry")
		return "", nil
	}
	providerDir := filepath.Join(dir, "provider")
	build := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(providerDir, "terraform-provider-meshstack"), ".")
	build.Dir = providerCheckout
	if output, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build the meshStack provider: %w\n%s", err, output)
	}
	cliConfig := filepath.Join(dir, "tofu.tfrc")
	content := fmt.Sprintf(`provider_installation {
  dev_overrides {
    "registry.opentofu.org/meshcloud/meshstack" = %q
  }
  direct {}
}
`, providerDir)
	return cliConfig, os.WriteFile(cliConfig, []byte(content), 0o600)
}

// reportCoverage leaves coverage that `-test.gocoverdir` collects to whoever asked for it.
func reportCoverage(ctx context.Context, coverDir, dir string) {
	if !strings.HasPrefix(coverDir, dir) {
		return
	}
	percent := exec.CommandContext(ctx, "go", "tool", "covdata", "percent", "-i="+coverDir)
	percent.Dir = moduleRoot
	percent.Stdout, percent.Stderr = os.Stdout, os.Stderr
	if err := percent.Run(); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "reporting the coverage of the runners failed:", err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
