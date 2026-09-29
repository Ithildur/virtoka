// Package operationalmetrics exposes bounded deployment metrics without
// making Prometheus part of the platform's business model.
package operationalmetrics

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const collectionTimeout = 3 * time.Second

type snapshotSource interface {
	OperationalMetrics(context.Context, time.Time) (store.OperationalSnapshot, error)
}

type hostConnections interface {
	Connected(domain.HostID, string) bool
}

// Metrics owns one private Prometheus registry. Disabled deployments do not
// construct it and pay no request or RPC instrumentation cost.
type Metrics struct {
	registry        *prometheus.Registry
	httpDuration    *prometheus.HistogramVec
	nodeRPCDuration *prometheus.HistogramVec
}

// New constructs the fixed low-cardinality metric surface.
func New(source snapshotSource, connections hostConnections) (*Metrics, error) {
	if source == nil || connections == nil {
		return nil, fmt.Errorf("operational metrics dependencies are required")
	}
	metrics := &Metrics{
		registry: prometheus.NewRegistry(),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "virtoka_http_request_duration_seconds",
			Help:    "Duration of Panel API requests by method, route template, and response status class.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}, []string{"method", "route", "status_class"}),
		nodeRPCDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "virtoka_node_rpc_duration_seconds",
			Help:    "Duration of unary Node RPC wire attempts by registered method and bounded result class.",
			Buckets: []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
		}, []string{"method", "result"}),
	}
	for _, metric := range []prometheus.Collector{
		metrics.httpDuration,
		metrics.nodeRPCDuration,
		newCollector(source, connections),
	} {
		if err := metrics.registry.Register(metric); err != nil {
			return nil, fmt.Errorf("register operational metric: %w", err)
		}
	}
	return metrics, nil
}

// Handler serves only the Prometheus scrape path on the dedicated listener.
func (metrics *Metrics) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(metrics.registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true, MaxRequestsInFlight: 1, Timeout: 5 * time.Second,
	}))
	return mux
}

// InstrumentHTTP observes the versioned API and health handlers. Route labels
// come only from registered HTTP patterns; unmatched requests never expose raw URLs.
func (metrics *Metrics) InstrumentHTTP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		started := time.Now()
		writer := &statusWriter{ResponseWriter: w}
		ctx, pattern := httpboundary.TrackRoute(request.Context())
		next.ServeHTTP(writer, request.WithContext(ctx))
		metrics.httpDuration.WithLabelValues(
			httpMethod(request.Method), cmp.Or(*pattern, "unmatched"), statusClass(writer.Status()),
		).Observe(time.Since(started).Seconds())
	})
}

// ObserveNodeRPC implements nodeclient.RPCObserver at the unary wire boundary.
func (metrics *Metrics) ObserveNodeRPC(method nodeproto.Method, elapsed time.Duration, err error) {
	metrics.nodeRPCDuration.WithLabelValues(string(method), nodeRPCResult(err)).Observe(elapsed.Seconds())
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (writer *statusWriter) WriteHeader(status int) {
	if writer.status == 0 {
		writer.status = status
	}
	writer.ResponseWriter.WriteHeader(status)
}

func (writer *statusWriter) Write(body []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.ResponseWriter.Write(body)
}

func (writer *statusWriter) Unwrap() http.ResponseWriter {
	return writer.ResponseWriter
}

func (writer *statusWriter) Status() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

func httpMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "other"
	}
}

func statusClass(status int) string {
	if status < 100 || status > 599 {
		return "other"
	}
	return strconv.Itoa(status/100) + "xx"
}

func nodeRPCResult(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case nodeclient.IsUnavailable(err):
		return "unavailable"
	}
	if _, ok := errors.AsType[*nodeclient.RemoteError](err); ok {
		return "remote_error"
	}
	if transport, ok := errors.AsType[*nodeclient.TransportError](err); ok {
		return string(transport.Layer)
	}
	return "error"
}

type collector struct {
	source      snapshotSource
	connections hostConnections

	collectionSuccess *prometheus.Desc
	operations        *prometheus.Desc
	operationAge      *prometheus.Desc
	schedulerLag      *prometheus.Desc
	nodeConnected     *prometheus.Desc
	meterBacklog      *prometheus.Desc
	meterACKLag       *prometheus.Desc
	outboxPending     *prometheus.Desc
	outboxAge         *prometheus.Desc
}

func newCollector(source snapshotSource, connections hostConnections) *collector {
	return &collector{
		source: source, connections: connections,
		collectionSuccess: prometheus.NewDesc("virtoka_metrics_collection_success",
			"Whether the latest durable operational snapshot was collected successfully.", nil, nil),
		operations: prometheus.NewDesc("virtoka_operations",
			"Current active Operations by state and registered operation type.", []string{"state", "type"}, nil),
		operationAge: prometheus.NewDesc("virtoka_operation_oldest_age_seconds",
			"Age of the oldest active Operation in each state.", []string{"state"}, nil),
		schedulerLag: prometheus.NewDesc("virtoka_scheduler_lag_seconds",
			"Maximum overdue scheduler watermark by worker domain.", []string{"worker"}, nil),
		nodeConnected: prometheus.NewDesc("virtoka_node_connected",
			"Whether an enrolled Host currently has an authenticated Node control lane.", []string{"host_id"}, nil),
		meterBacklog: prometheus.NewDesc("virtoka_meter_backlog_bytes",
			"Latest observed unacknowledged Node Meter outbox bytes by enrolled Host.", []string{"host_id"}, nil),
		meterACKLag: prometheus.NewDesc("virtoka_meter_ack_lag_seconds",
			"Age of the latest durable Meter ACK watermark by enrolled Host.", []string{"host_id"}, nil),
		outboxPending: prometheus.NewDesc("virtoka_outbox_pending",
			"Current pending notification work by fixed delivery channel.", []string{"channel"}, nil),
		outboxAge: prometheus.NewDesc("virtoka_outbox_oldest_age_seconds",
			"Age of the oldest pending notification work by fixed delivery channel.", []string{"channel"}, nil),
	}
}

func (collector *collector) Describe(descriptions chan<- *prometheus.Desc) {
	for _, description := range []*prometheus.Desc{
		collector.collectionSuccess, collector.operations, collector.operationAge,
		collector.schedulerLag, collector.nodeConnected, collector.meterBacklog,
		collector.meterACKLag, collector.outboxPending, collector.outboxAge,
	} {
		descriptions <- description
	}
}

func (collector *collector) Collect(metrics chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), collectionTimeout)
	defer cancel()
	snapshot, err := collector.source.OperationalMetrics(ctx, time.Now().UTC())
	if err != nil {
		metrics <- prometheus.MustNewConstMetric(collector.collectionSuccess, prometheus.GaugeValue, 0)
		return
	}
	metrics <- prometheus.MustNewConstMetric(collector.collectionSuccess, prometheus.GaugeValue, 1)
	for _, operation := range snapshot.Operations {
		metrics <- prometheus.MustNewConstMetric(collector.operations, prometheus.GaugeValue,
			float64(operation.Count), operation.State, operation.Type)
	}
	for _, operation := range snapshot.OperationAges {
		metrics <- prometheus.MustNewConstMetric(collector.operationAge, prometheus.GaugeValue,
			operation.AgeSeconds, operation.State)
	}
	for _, scheduler := range snapshot.Schedulers {
		metrics <- prometheus.MustNewConstMetric(collector.schedulerLag, prometheus.GaugeValue,
			scheduler.LagSeconds, scheduler.Worker)
	}
	for _, host := range snapshot.Hosts {
		hostID := strconv.FormatInt(int64(host.ID), 10)
		value := 0.0
		if collector.connections.Connected(host.ID, host.InstallationID) {
			value = 1
		}
		metrics <- prometheus.MustNewConstMetric(collector.nodeConnected, prometheus.GaugeValue, value, hostID)
		if host.MeterObserved {
			metrics <- prometheus.MustNewConstMetric(collector.meterBacklog, prometheus.GaugeValue,
				float64(host.MeterBacklogBytes), hostID)
		}
		if host.MeterACKObserved {
			metrics <- prometheus.MustNewConstMetric(collector.meterACKLag, prometheus.GaugeValue,
				host.MeterACKLagSeconds, hostID)
		}
	}
	for _, outbox := range snapshot.Outbox {
		metrics <- prometheus.MustNewConstMetric(collector.outboxPending, prometheus.GaugeValue,
			float64(outbox.Pending), outbox.Channel)
		metrics <- prometheus.MustNewConstMetric(collector.outboxAge, prometheus.GaugeValue,
			outbox.OldestAgeSeconds, outbox.Channel)
	}
}
