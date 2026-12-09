package testacc

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"io"
	gohttp "net/http"
	"net/http/httputil"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/testacc/harness"
	"github.com/meshcloud/building-block-runner/v2/internal/testacc/runnerproc"
)

func TestAccUnreadableClaimReportedFailed(t *testing.T) {
	t.Parallel()
	s := requireSuite(t)

	proxyUrl, corrupted := integersAsStringsInFirstClaim(t, s)

	d := harness.Deploy(t, s, harness.Case{
		Files:              testdataDir(t, "sleep"),
		ImplementationType: "TERRAFORM",
		Runner:             runnerproc.Options{ForType: "tf", ApiUrl: proxyUrl},
		Vars:               map[string]any{"sleep_seconds": 1, "approve_manual_triggers": false, "wait_for_completion": true, "pre_run_script": nil},
	})

	require.True(t, corrupted.Load(), "the proxy turned no INTEGER input of a claim answer into a string")
	runLog := d.RequireAction(t, client.BuildingBlockActionReviewErrors)
	assert.Equal(t, failed, d.ReadRun(t, d.LatestRunUuid(t)).Status)
	assert.Contains(t, runLog, "The runner claimed this run but could not read it")
}

func integersAsStringsInFirstClaim(t *testing.T, s harness.Suite) (string, *atomic.Bool) {
	t.Helper()
	corrupted := &atomic.Bool{}
	return s.ServeApiProxy(t, func(proxy *httputil.ReverseProxy) gohttp.Handler {
		proxy.ModifyResponse = func(res *gohttp.Response) error {
			if !isClaim(res.Request) || res.StatusCode != gohttp.StatusCreated || corrupted.Load() {
				return nil
			}
			body, err := io.ReadAll(res.Body)
			if err != nil {
				return err
			}
			body, changed, err := integersAsStrings(body)
			if err != nil {
				return err
			}
			corrupted.Store(changed > 0)
			res.Body = io.NopCloser(bytes.NewReader(body))
			res.ContentLength = int64(len(body))
			res.Header.Set("Content-Length", strconv.Itoa(len(body)))
			return nil
		}
		return gohttp.HandlerFunc(func(w gohttp.ResponseWriter, r *gohttp.Request) {
			if isClaim(r) {
				r.Header.Del("Accept-Encoding")
			}
			proxy.ServeHTTP(w, r)
		})
	}), corrupted
}

func isClaim(r *gohttp.Request) bool {
	return r.Method == gohttp.MethodPost && strings.HasSuffix(r.URL.Path, "/create") && r.URL.Query().Has("forRunnerUuid")
}

func integersAsStrings(body []byte) (_ []byte, changed int, _ error) {
	var run map[string]any
	if err := json.Unmarshal(body, &run); err != nil {
		return nil, 0, err
	}
	spec, _ := run["spec"].(map[string]any)
	buildingBlock, _ := spec["buildingBlock"].(map[string]any)
	buildingBlockSpec, _ := buildingBlock["spec"].(map[string]any)
	inputs, _ := buildingBlockSpec["inputs"].([]any)
	for _, input := range inputs {
		if input, ok := input.(map[string]any); ok && input["type"] == "INTEGER" {
			input["value"] = fmt.Sprint(input["value"])
			changed++
		}
	}
	body, err := json.Marshal(run, json.Deterministic(true))
	return body, changed, err
}
