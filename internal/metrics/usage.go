package metrics

import (
	"slices"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

const (
	labelProvider     = "provider"
	labelMainProvider = "main_provider"
	labelTool         = "tool"
	labelSource       = "source"

	// labelOther replaces the label values beyond a cap, which bounds the number of series.
	labelOther = "other"
	labelNone  = "none"
)

var (
	labelCapProviderVersions = labelCap{max: 50}
	labelCapMainProviders    = labelCap{max: 10}
	labelCapTools            = labelCap{max: 20}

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

func ObserveUsage(record usage.Record) {
	for provider, version := range record.Providers {
		tfProviderRuns.WithLabelValues(labelCapProviderVersions.values(provider, version)...).Inc()
	}
	for _, tool := range record.Tools {
		tfToolRuns.WithLabelValues(labelCapTools.values(tool.Name, tool.Source)...).Inc()
	}
	if record.State == nil {
		return
	}
	mainProvider := labelNone
	if record.State.MainProvider != "" {
		mainProvider = labelCapMainProviders.values(record.State.MainProvider)[0]
	}
	tfStateSize.WithLabelValues(mainProvider).Observe(float64(record.State.Bytes))
	tfStateResources.WithLabelValues(mainProvider).Observe(float64(record.State.Resources))
}

type labelCap struct {
	max  int
	mu   sync.Mutex
	seen map[string]bool
}

// values gives each value as labelOther once the cap has other combinations of values.
func (c *labelCap) values(values ...string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.Join(values, "\x00")
	if !c.seen[key] && len(c.seen) >= c.max {
		return slices.Repeat([]string{labelOther}, len(values))
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	c.seen[key] = true
	return values
}
