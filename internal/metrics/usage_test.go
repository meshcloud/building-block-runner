package metrics

import (
	"fmt"
	"strings"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

func histogramCounts(t *testing.T, name string) map[string]uint64 {
	t.Helper()
	counts := map[string]uint64{}
	for _, metric := range gathered(t, name) {
		counts[labelValue(metric, labelMainProvider)] = metric.GetHistogram().GetSampleCount()
	}
	return counts
}

func counterValues(t *testing.T, name string) map[string]float64 {
	t.Helper()
	values := map[string]float64{}
	for _, metric := range gathered(t, name) {
		var labels []string
		for _, label := range metric.GetLabel() {
			labels = append(labels, fmt.Sprintf("%s=%q", label.GetName(), label.GetValue()))
		}
		values[strings.Join(labels, ",")] = metric.GetCounter().GetValue()
	}
	return values
}

func gathered(t *testing.T, name string) []*dto.Metric {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() == name {
			return family.GetMetric()
		}
	}
	return nil
}

func labelValue(metric *dto.Metric, name string) string {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}

func Test_ObserveUsage_OfANoopRun_ExposesItsSeries(t *testing.T) {
	tfRuns.Reset()
	tfProviderRuns.Reset()
	tfStateSize.Reset()
	tfStateResources.Reset()
	tfToolRuns.Reset()

	ObserveUsage(usage.Record{
		Mode:      "apply",
		Backend:   usage.BackendMeshStack,
		Providers: map[string]string{"hashicorp/external": "2.3.5"},
		State:     &usage.State{Bytes: 180},
		Tools:     []usage.Tool{{Name: "awscli2", Source: usage.ToolSourceWrapper}, {Name: "jq", Source: usage.ToolSourceProfile}},
	}, ResultSucceeded)
	ObserveUsage(usage.Record{Mode: "destroy", Workspace: true, Backend: "s3"}, ResultFailed)

	assert.Equal(t, map[string]float64{
		`backend="meshstack",mode="apply",pre_run_script="false",result="succeeded",workspace="false"`: 1,
		`backend="s3",mode="destroy",pre_run_script="false",result="failed",workspace="true"`:          1,
	}, counterValues(t, "building_block_runner_tf_runs_total"))
	assert.Equal(t, map[string]float64{`provider="hashicorp/external",version="2.3.5"`: 1}, counterValues(t, "building_block_runner_tf_provider_runs_total"))
	assert.Equal(t, map[string]float64{
		`source="profile",tool="jq"`:      1,
		`source="wrapper",tool="awscli2"`: 1,
	}, counterValues(t, "building_block_runner_tf_tool_runs_total"))
	assert.Equal(t, map[string]uint64{labelNone: 1}, histogramCounts(t, "building_block_runner_tf_state_size_bytes"))
	assert.Equal(t, map[string]uint64{labelNone: 1}, histogramCounts(t, "building_block_runner_tf_state_resources"))
}

func Test_ObserveUsage_BeyondTheCap_CountsAsOther(t *testing.T) {
	tfStateSize.Reset()
	for i := range maxMainProviders + 1 {
		ObserveUsage(usage.Record{Mode: "apply", State: &usage.State{Resources: 1, MainProvider: fmt.Sprintf("example/capped-%03d", i)}}, ResultSucceeded)
	}

	counts := histogramCounts(t, "building_block_runner_tf_state_size_bytes")
	assert.Len(t, counts, maxMainProviders+1)
	assert.Equal(t, uint64(1), counts[labelOther])
}

func Test_LabelCap_AdmitsKnownValuesBeyondTheCap(t *testing.T) {
	capped := labelCap{max: 2}

	assert.True(t, capped.admit("a"))
	assert.True(t, capped.admit("b"))
	assert.False(t, capped.admit("c"))
	assert.True(t, capped.admit("a"))
}
