package metrics

import (
	"strconv"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

const (
	labelProvider     = "provider"
	labelMode         = "mode"
	labelPreRunScript = "pre_run_script"
	labelWorkspace    = "workspace"
	labelBackend      = "backend"
	labelMainProvider = "main_provider"
	labelTool         = "tool"
	labelSource       = "source"

	// labelOther replaces the label values beyond a cap, so that rare providers cannot grow the series without bound.
	labelOther = "other"
	labelNone  = "none"

	maxProviderVersions = 200
	maxMainProviders    = 50
	maxTools            = 100
)

var (
	tfRuns = factory.NewCounterVec(prometheus.CounterOpts{
		Name: metricPrefix + "tf_runs_total",
		Help: "Total number of finished tf runs that reported their usage",
	}, []string{labelMode, labelResult, labelPreRunScript, labelWorkspace, labelBackend})
	tfProviderRuns = factory.NewCounterVec(prometheus.CounterOpts{
		Name: metricPrefix + "tf_provider_runs_total",
		Help: "Total number of finished tf runs per provider and version in their lock file",
	}, []string{labelProvider, labelVersion})
	tfToolRuns = factory.NewCounterVec(prometheus.CounterOpts{
		Name: metricPrefix + "tf_tool_runs_total",
		Help: "Total number of finished tf runs per Nix tool they used",
	}, []string{labelTool, labelSource})
	tfStateSize = factory.NewHistogramVec(prometheus.HistogramOpts{
		Name:    metricPrefix + "tf_state_size_bytes",
		Help:    "Size of the state of finished tf runs, by the provider with the most managed resources",
		Buckets: prometheus.ExponentialBuckets(1024, 4, 9),
	}, []string{labelMainProvider})
	tfStateResources = factory.NewHistogramVec(prometheus.HistogramOpts{
		Name:    metricPrefix + "tf_state_resources",
		Help:    "Number of managed resource instances in the state of finished tf runs, by the provider with the most of them",
		Buckets: prometheus.ExponentialBuckets(1, 2, 12),
	}, []string{labelMainProvider})
)

var (
	providerVersions = labelCap{max: maxProviderVersions}
	mainProviders    = labelCap{max: maxMainProviders}
	tools            = labelCap{max: maxTools}
)

func ObserveUsage(record usage.Record, result string) {
	tfRuns.WithLabelValues(record.Mode, result, strconv.FormatBool(record.PreRunScript), strconv.FormatBool(record.Workspace), record.Backend).Inc()
	for provider, version := range record.Providers {
		if providerVersions.admit(provider + "@" + version) {
			tfProviderRuns.WithLabelValues(provider, version).Inc()
		} else {
			tfProviderRuns.WithLabelValues(labelOther, labelOther).Inc()
		}
	}
	for _, tool := range record.Tools {
		if tools.admit(tool.Name + "@" + tool.Source) {
			tfToolRuns.WithLabelValues(tool.Name, tool.Source).Inc()
		} else {
			tfToolRuns.WithLabelValues(labelOther, labelOther).Inc()
		}
	}
	if record.State == nil {
		return
	}
	mainProvider := labelNone
	if record.State.MainProvider != "" {
		mainProvider = labelOther
		if mainProviders.admit(record.State.MainProvider) {
			mainProvider = record.State.MainProvider
		}
	}
	tfStateSize.WithLabelValues(mainProvider).Observe(float64(record.State.Bytes))
	tfStateResources.WithLabelValues(mainProvider).Observe(float64(record.State.Resources))
}

type labelCap struct {
	max  int
	mu   sync.Mutex
	seen map[string]bool
}

func (c *labelCap) admit(value string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen[value] {
		return true
	}
	if len(c.seen) >= c.max {
		return false
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	c.seen[value] = true
	return true
}
