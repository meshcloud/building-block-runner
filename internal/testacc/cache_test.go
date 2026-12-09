package testacc

import (
	"bufio"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/meshcloud/meshstack-cli/client/http"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/harness"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/runnerproc"
)

const cacheRequestsMetric = "building_block_runner_cache_requests_total"

// fetchNixPathScript substitutes the hello source tarball, a small path without references, into a store of its own,
// so the store of the machine cannot answer it.
const fetchNixPathScript = `store=$(mktemp -d)
trap 'chmod -R u+w "$store"; rm -rf "$store"' EXIT
nix-store --store "$store" --realise /nix/store/wj7phsmi7ncidl8k00p489krqss7n9sd-hello-2.12.3.tar.gz`

func TestAccCache(t *testing.T) {
	t.Parallel()
	s := requireSuite(t)
	t.Cleanup(func() {
		if t.Failed() {
			log, err := os.ReadFile(s.CacheLog)
			require.NoError(t, err)
			t.Logf("log of the runner-cache:\n%s", log)
		}
	})

	d := harness.Deploy(t, s, harness.Case{
		Files:              caseFiles(t),
		Bootstrap:          tfblockBootstrap(t),
		ImplementationType: "TERRAFORM",
		Runner:             runnerproc.Options{ForType: "tf"},
		Vars:               map[string]any{"pre_run_script": fetchNixPathScript},
	})
	d.RequireAction(t, client.BuildingBlockActionNoAction)
	d.DestroyBuildingBlock(t)

	requests := cacheRequests(t, s.CacheEndpoint)
	for _, labels := range slices.Sorted(maps.Keys(requests)) {
		t.Logf("%s{%s} %g", cacheRequestsMetric, labels, requests[labels])
	}
	assert.Positive(t, requests[`kind="provider-zip",result="hit"`], "the DESTROY run takes the provider zip that the apply stored")
	assert.Positive(t, requests[`kind="nix",result="hit"`], "the DESTROY run takes the Nix path that the apply stored")
}

// cacheRequests maps the labels of each series of the cache's request counter, such as
// `kind="provider-zip",result="hit"`, to its value.
func cacheRequests(t *testing.T, endpoint string) map[string]float64 {
	t.Helper()
	metrics, err := url.Parse(endpoint + "/metrics")
	require.NoError(t, err)
	body, err := executor.NewHttpClient().DoRequest(t.Context(), http.MethodGet, metrics)
	require.NoError(t, err)
	defer func() { _ = body.Close() }()
	requests := map[string]float64{}
	lines := bufio.NewScanner(body)
	for lines.Scan() {
		series, ok := strings.CutPrefix(lines.Text(), cacheRequestsMetric+"{")
		if !ok {
			continue
		}
		labels, value, ok := strings.Cut(series, "} ")
		require.Truef(t, ok, "unexpected series %q", lines.Text())
		requests[labels], err = strconv.ParseFloat(value, 64)
		require.NoError(t, err)
	}
	require.NoError(t, lines.Err())
	return requests
}
