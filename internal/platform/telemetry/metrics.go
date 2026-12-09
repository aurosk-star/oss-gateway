package telemetry

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/felixge/httpsnoop"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Metrics struct {
	token    string
	handler  http.Handler
	requests *prometheus.HistogramVec
	bytes    *prometheus.CounterVec
	worker   *prometheus.HistogramVec
}

func New(db *sql.DB, token string) *Metrics {
	m := &Metrics{token: token}
	if token == "" {
		return m
	}
	registry := prometheus.NewRegistry()
	m.requests = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "oss_gateway_http_request_duration_seconds", Help: "HTTP request duration by listener, method and status.",
	}, []string{"listener", "method", "status"})
	m.bytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "oss_gateway_http_transferred_bytes_total", Help: "Request body bytes consumed and response body bytes sent.",
	}, []string{"listener", "method", "direction"})
	m.worker = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "oss_gateway_worker_duration_seconds", Help: "Worker operation duration and invocation count by outcome.",
	}, []string{"worker", "outcome"})
	registry.MustRegister(m.requests, m.bytes, m.worker, newDatabaseCollector(db))
	m.handler = promhttp.HandlerFor(registry, promhttp.HandlerOpts{Timeout: 5 * time.Second, MaxRequestsInFlight: 2})
	return m
}

func (m *Metrics) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, present := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !present || m.token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(m.token)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	m.handler.ServeHTTP(w, r)
}

func (m *Metrics) HTTP(listener string, next http.Handler) http.Handler {
	if next == nil || m.handler == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.Method
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		default:
			method = "other"
		}
		body := &countedBody{ReadCloser: r.Body}
		if r.Body != nil {
			r.Body = body
		}
		observation := httpsnoop.CaptureMetrics(next, w, r)
		m.requests.WithLabelValues(listener, method, strconv.Itoa(observation.Code)).Observe(observation.Duration.Seconds())
		m.bytes.WithLabelValues(listener, method, "in").Add(float64(body.size))
		m.bytes.WithLabelValues(listener, method, "out").Add(float64(observation.Written))
	})
}

type countedBody struct {
	io.ReadCloser
	size int64
}

func (b *countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.size += int64(n)
	return n, err
}

func (m *Metrics) ObserveWorker(worker string, started time.Time, err error) {
	if m.worker == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	m.worker.WithLabelValues(worker, outcome).Observe(time.Since(started).Seconds())
}

type databaseCollector struct {
	db                                               *sql.DB
	pool, waits, waitDuration, queue, queueAvailable *prometheus.Desc
}

func newDatabaseCollector(db *sql.DB) *databaseCollector {
	return &databaseCollector{db: db,
		pool:           prometheus.NewDesc("oss_gateway_database_connections", "Database pool connection counts.", []string{"state"}, nil),
		waits:          prometheus.NewDesc("oss_gateway_database_connection_waits_total", "Database connection waits.", nil, nil),
		waitDuration:   prometheus.NewDesc("oss_gateway_database_connection_wait_seconds_total", "Time spent waiting for database connections.", nil, nil),
		queue:          prometheus.NewDesc("oss_gateway_queue_items", "Number of unfinished items by worker queue.", []string{"queue"}, nil),
		queueAvailable: prometheus.NewDesc("oss_gateway_queue_query_success", "Whether queue counts were read from PostgreSQL.", nil, nil),
	}
}

func (c *databaseCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range []*prometheus.Desc{c.pool, c.waits, c.waitDuration, c.queue, c.queueAvailable} {
		ch <- desc
	}
}

func (c *databaseCollector) Collect(ch chan<- prometheus.Metric) {
	stats := c.db.Stats()
	for state, count := range map[string]int{"open": stats.OpenConnections, "in_use": stats.InUse, "idle": stats.Idle, "max": stats.MaxOpenConnections} {
		ch <- prometheus.MustNewConstMetric(c.pool, prometheus.GaugeValue, float64(count), state)
	}
	ch <- prometheus.MustNewConstMetric(c.waits, prometheus.CounterValue, float64(stats.WaitCount))
	ch <- prometheus.MustNewConstMetric(c.waitDuration, prometheus.CounterValue, stats.WaitDuration.Seconds())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var replicas, direct, files, multipart int64
	err := c.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM replica_tasks WHERE status IN ('pending','running')),
		(SELECT count(*) FROM direct_upload_tasks WHERE status IN ('queued','processing','cleanup_pending','cancelling','expiring')
			OR (status = 'failed' AND retryable)),
		(SELECT count(*) FROM private_files WHERE status IN ('pending','deleting')),
		(SELECT count(*) FROM s3multipart_blobs b WHERE NOT EXISTS (SELECT 1 FROM s3multipart_parts p WHERE p.blob_id = b.id))
	`).Scan(&replicas, &direct, &files, &multipart)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(c.queueAvailable, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.queueAvailable, prometheus.GaugeValue, 1)
	for name, count := range map[string]int64{"replica": replicas, "direct_upload": direct, "private_file_cleanup": files, "multipart_cleanup": multipart} {
		ch <- prometheus.MustNewConstMetric(c.queue, prometheus.GaugeValue, float64(count), name)
	}
}
