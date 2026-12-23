package gostcore

import (
	"encoding/json"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/go-gost/core/metrics"
	xmetrics "github.com/go-gost/x/metrics"
)

// StatsSnapshot holds live traffic and runtime memory stats serialized as JSON for Swift.
type StatsSnapshot struct {
	Running          bool   `json:"running"`
	BytesIn          uint64 `json:"bytesIn"`
	BytesOut         uint64 `json:"bytesOut"`
	RequestsTotal    uint64 `json:"requestsTotal"`
	RequestsInFlight int64  `json:"requestsInFlight"`
	HandlerErrors    uint64 `json:"handlerErrors"`
	ChainErrors      uint64 `json:"chainErrors"`
	ServicesCount    int64  `json:"servicesCount"`
	HeapAllocBytes   uint64 `json:"heapAllocBytes"`
	SysBytes         uint64 `json:"sysBytes"`
	Goroutines       int    `json:"goroutines"`
	UptimeSeconds    int64  `json:"uptimeSeconds"`
}

// iosMetrics is a lightweight atomic metrics sink implementing core/metrics.Metrics
// without starting a Prometheus HTTP server or allocating label maps per connection.
type iosMetrics struct {
	bytesIn          uint64
	bytesOut         uint64
	requestsTotal    uint64
	requestsInFlight int64
	handlerErrors    uint64
	chainErrors      uint64
	servicesCount    int64
}

func newIOSMetrics() *iosMetrics {
	return &iosMetrics{}
}

func (m *iosMetrics) reset() {
	atomic.StoreUint64(&m.bytesIn, 0)
	atomic.StoreUint64(&m.bytesOut, 0)
	atomic.StoreUint64(&m.requestsTotal, 0)
	atomic.StoreInt64(&m.requestsInFlight, 0)
	atomic.StoreUint64(&m.handlerErrors, 0)
	atomic.StoreUint64(&m.chainErrors, 0)
	atomic.StoreInt64(&m.servicesCount, 0)
}

func (m *iosMetrics) Counter(name metrics.MetricName, _ metrics.Labels) metrics.Counter {
	switch name {
	case xmetrics.MetricServiceTransferInputBytesCounter:
		return atomicUint64Counter{ptr: &m.bytesIn}
	case xmetrics.MetricServiceTransferOutputBytesCounter:
		return atomicUint64Counter{ptr: &m.bytesOut}
	case xmetrics.MetricServiceRequestsCounter:
		return atomicUint64Counter{ptr: &m.requestsTotal}
	case xmetrics.MetricServiceHandlerErrorsCounter:
		return atomicUint64Counter{ptr: &m.handlerErrors}
	case xmetrics.MetricChainErrorsCounter:
		return atomicUint64Counter{ptr: &m.chainErrors}
	default:
		return noopCounter{}
	}
}

func (m *iosMetrics) Gauge(name metrics.MetricName, _ metrics.Labels) metrics.Gauge {
	switch name {
	case xmetrics.MetricServiceRequestsInFlightGauge:
		return atomicInt64Gauge{ptr: &m.requestsInFlight}
	case xmetrics.MetricServicesGauge:
		return atomicInt64Gauge{ptr: &m.servicesCount}
	default:
		return noopGauge{}
	}
}

func (m *iosMetrics) Observer(_ metrics.MetricName, _ metrics.Labels) metrics.Observer {
	return noopObserver{}
}

func (m *iosMetrics) snapshotJSON(running bool, startedAt time.Time, activeServices int) string {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	var uptime int64
	if running && !startedAt.IsZero() {
		uptime = int64(time.Since(startedAt).Seconds())
	}

	snap := StatsSnapshot{
		Running:          running,
		BytesIn:          atomic.LoadUint64(&m.bytesIn),
		BytesOut:         atomic.LoadUint64(&m.bytesOut),
		RequestsTotal:    atomic.LoadUint64(&m.requestsTotal),
		RequestsInFlight: atomic.LoadInt64(&m.requestsInFlight),
		HandlerErrors:    atomic.LoadUint64(&m.handlerErrors),
		ChainErrors:      atomic.LoadUint64(&m.chainErrors),
		ServicesCount:    int64(activeServices),
		HeapAllocBytes:   mem.HeapAlloc,
		SysBytes:         mem.Sys,
		Goroutines:       runtime.NumGoroutine(),
		UptimeSeconds:    uptime,
	}

	data, err := json.Marshal(snap)
	if err != nil {
		return "{}"
	}
	return string(data)
}

type atomicUint64Counter struct {
	ptr *uint64
}

func (c atomicUint64Counter) Inc() {
	atomic.AddUint64(c.ptr, 1)
}

func (c atomicUint64Counter) Add(v float64) {
	if v > 0 {
		atomic.AddUint64(c.ptr, uint64(v))
	}
}

type atomicInt64Gauge struct {
	ptr *int64
}

func (g atomicInt64Gauge) Inc() {
	atomic.AddInt64(g.ptr, 1)
}

func (g atomicInt64Gauge) Dec() {
	atomic.AddInt64(g.ptr, -1)
}

func (g atomicInt64Gauge) Add(v float64) {
	atomic.AddInt64(g.ptr, int64(v))
}

func (g atomicInt64Gauge) Set(v float64) {
	atomic.StoreInt64(g.ptr, int64(v))
}

type noopCounter struct{}

func (noopCounter) Inc()        {}
func (noopCounter) Add(float64) {}

type noopGauge struct{}

func (noopGauge) Inc()        {}
func (noopGauge) Dec()        {}
func (noopGauge) Add(float64) {}
func (noopGauge) Set(float64) {}

type noopObserver struct{}

func (noopObserver) Observe(float64) {}
