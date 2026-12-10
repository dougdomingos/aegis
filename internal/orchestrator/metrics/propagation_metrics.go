// Package metrics exposes the Orchestrator's raw measurements in the
// Prometheus format, leaving every aggregate (percentiles, means) to the
// Prometheus server.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// observedStatuses are the statuses whose latency is observed by the
// histogram: both carry a real acknowledgement time, while a failed send
// carries none.
var observedStatuses = map[string]bool{"acked": true, "nacked": true}

// durationBuckets are the histogram upper bounds in seconds, spread around
// sub-second acknowledgements up to the propagation send timeout.
var durationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// packageSizeBuckets are the histogram upper bounds in bytes, growing by a
// factor of four from 256 B up to 16 MiB, past the gRPC message size limit.
var packageSizeBuckets = prometheus.ExponentialBuckets(256, 4, 9)

// PropagationMetrics records propagation outcomes, acknowledgement latency
// and package sizes, along with the process CPU and memory usage, and serves
// them through its own Prometheus registry.
type PropagationMetrics struct {
	registry    *prometheus.Registry
	duration    *prometheus.HistogramVec
	total       *prometheus.CounterVec
	packageSize prometheus.Histogram
}

// NewPropagationMetrics creates a PropagationMetrics with its instruments
// registered into a private registry.
func NewPropagationMetrics() *PropagationMetrics {
	registry := prometheus.NewRegistry()

	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "aegis_propagation_duration_seconds",
		Help:    "Time between sending a package propagation and its acknowledgement, by group and status.",
		Buckets: durationBuckets,
	}, []string{"group", "status"})

	total := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "aegis_propagations_total",
		Help: "Package propagation outcomes, by group and status.",
	}, []string{"group", "status"})

	packageSize := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "aegis_propagation_package_size_bytes",
		Help:    "Wire size of the package propagations sent to the Sentinels.",
		Buckets: packageSizeBuckets,
	})

	registry.MustRegister(
		duration,
		total,
		packageSize,
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	return &PropagationMetrics{registry: registry, duration: duration, total: total, packageSize: packageSize}
}

// RecordPropagation counts one propagation outcome for the group. The latency
// is observed only for acked and nacked propagations and ignored otherwise.
func (m *PropagationMetrics) RecordPropagation(group, status string, latency time.Duration) {
	m.total.WithLabelValues(group, status).Inc()

	if observedStatuses[status] {
		m.duration.WithLabelValues(group, status).Observe(latency.Seconds())
	}
}

// RecordPackageSize observes the wire size, in bytes, of one package sent to a
// Sentinel.
func (m *PropagationMetrics) RecordPackageSize(bytes int) {
	m.packageSize.Observe(float64(bytes))
}

// Handler returns the HTTP handler that serves the registry in the Prometheus
// text format.
func (m *PropagationMetrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
