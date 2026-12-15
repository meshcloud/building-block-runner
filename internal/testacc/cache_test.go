package testacc

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/meshcloud/meshstack-cli/client/http"
	"github.com/prometheus/client_golang/prometheus/testutil/promlint"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/harness"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/runnerproc"
)

const (
	cacheRequestsMetric = "building_block_runner_cache_requests_total"
	cacheDurationMetric = "building_block_runner_cache_serve_duration_seconds"
)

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
		Vars:               map[string]any{"pre_run_script": fetchNixPathScript, "enforce_lock_file": true},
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
// `kind="provider-zip",result="hit"`, to its value. It fails the test when /metrics breaks the text format.
func cacheRequests(t *testing.T, endpoint string) map[string]float64 {
	t.Helper()
	metrics, err := url.Parse(endpoint + "/metrics")
	require.NoError(t, err)
	response, err := executor.NewHttpClient().DoRequest(t.Context(), http.MethodGet, metrics)
	require.NoError(t, err)
	defer func() { _ = response.Close() }()
	body, err := io.ReadAll(response)
	require.NoError(t, err)

	problems, err := promlint.New(bytes.NewReader(body)).Lint()
	require.NoError(t, err)
	require.Empty(t, problems, "promlint")
	parser := expfmt.NewTextParser(model.UTF8Validation)
	families, err := parser.TextToMetricFamilies(bytes.NewReader(body))
	require.NoError(t, err)

	requests := map[string]float64{}
	for _, m := range families[cacheRequestsMetric].GetMetric() {
		requests[labelString(m)] = m.GetCounter().GetValue()
	}
	for _, m := range families[cacheDurationMetric].GetMetric() {
		labels := labelString(m)
		h := m.GetHistogram()
		var bounds []float64
		var previous uint64
		for _, b := range h.GetBucket() {
			bounds = append(bounds, b.GetUpperBound())
			assert.GreaterOrEqualf(t, b.GetCumulativeCount(), previous, "bucket le=%g of {%s} is not cumulative", b.GetUpperBound(), labels)
			previous = b.GetCumulativeCount()
		}
		// The parser keeps the buckets in the order of the text, which Prometheus requires to be ascending.
		assert.Truef(t, slices.IsSorted(bounds) && slices.Contains(bounds, math.Inf(1)), "buckets of {%s}: %v", labels, bounds)
		assert.Equalf(t, h.GetSampleCount(), previous, "+Inf bucket and _count of {%s}", labels)
		assert.InDeltaf(t, requests[labels], float64(h.GetSampleCount()), 0, "_count of {%s} and %s", labels, cacheRequestsMetric)
	}
	return requests
}

func labelString(m *dto.Metric) string {
	pairs := make([]string, 0, len(m.GetLabel()))
	for _, l := range m.GetLabel() {
		pairs = append(pairs, fmt.Sprintf("%s=%q", l.GetName(), l.GetValue()))
	}
	return strings.Join(pairs, ",")
}
