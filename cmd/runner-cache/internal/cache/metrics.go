package cache

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const metricPrefix = "building_block_runner_cache_"

const (
	kindProviderVersions = "provider-versions"
	kindProviderDownload = "provider-download"
	kindProviderZip      = "provider-zip"
	kindNix              = "nix"
)

const (
	resultHit   = "hit"
	resultMiss  = "miss"
	resultStale = "stale"
	resultError = "error"
)

type metrics struct {
	registry    *prometheus.Registry
	requests    *prometheus.CounterVec
	durations   *prometheus.HistogramVec
	storedBytes prometheus.Gauge
	evictions   prometheus.Counter
}

func newMetrics() *metrics {
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	factory := promauto.With(registry)
	return &metrics{
		registry: registry,
		requests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: metricPrefix + "requests_total",
			Help: "Requests to the cache by the kind of object and the result",
		}, []string{"kind", "result"}),
		durations: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name:    metricPrefix + "serve_duration_seconds",
			Help:    "Time until the cache wrote the whole response, by the kind of object and the result",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 17),
		}, []string{"kind", "result"}),
		storedBytes: factory.NewGauge(prometheus.GaugeOpts{
			Name: metricPrefix + "stored_bytes",
			Help: "Size of the stored objects",
		}),
		evictions: factory.NewCounter(prometheus.CounterOpts{
			Name: metricPrefix + "evictions_total",
			Help: "Objects removed for room or for their age",
		}),
	}
}

// served records one request once its response is written. Its result stays error unless the handler sets another.
type served struct {
	metrics *metrics
	kind    string
	result  string
	start   time.Time
}

func (m *metrics) serve(kind string) *served {
	return &served{metrics: m, kind: kind, result: resultError, start: time.Now()}
}

func (s *served) done() {
	s.metrics.requests.WithLabelValues(s.kind, s.result).Inc()
	s.metrics.durations.WithLabelValues(s.kind, s.result).Observe(time.Since(s.start).Seconds())
}
