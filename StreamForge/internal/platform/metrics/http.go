package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type Registry struct {
	mu                sync.Mutex
	requests          map[string]uint64
	errors            map[string]uint64
	duration          map[string]float64
	gauges            map[string]float64
	counters          map[string]uint64
	observations      map[string]float64
	observationCounts map[string]uint64
}

func New() *Registry {
	return &Registry{requests: map[string]uint64{}, errors: map[string]uint64{}, duration: map[string]float64{}, gauges: map[string]float64{}, counters: map[string]uint64{}, observations: map[string]float64{}, observationCounts: map[string]uint64{}}
}
func (m *Registry) Inc(name string) {
	if !validMetricName(name) {
		return
	}
	m.mu.Lock()
	m.counters[name]++
	m.mu.Unlock()
}
func (m *Registry) Observe(name string, seconds float64) {
	if !validMetricName(name) {
		return
	}
	m.mu.Lock()
	m.observations[name] += seconds
	m.observationCounts[name]++
	m.mu.Unlock()
}
func (m *Registry) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(rw, r)
		method := safeLabel(r.Method)
		m.mu.Lock()
		m.requests[method]++
		m.duration[method] += time.Since(start).Seconds()
		if rw.status >= 400 {
			m.errors[method]++
		}
		m.mu.Unlock()
	})
}
func (m *Registry) SetGauge(name string, value float64) {
	if !validMetricName(name) {
		return
	}
	m.mu.Lock()
	m.gauges[name] = value
	m.mu.Unlock()
}
func (m *Registry) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	methods := make([]string, 0, len(m.requests))
	for method := range m.requests {
		methods = append(methods, method)
	}
	sort.Strings(methods)
	_, _ = fmt.Fprintln(w, "# HELP http_requests_total Total HTTP requests.")
	_, _ = fmt.Fprintln(w, "# TYPE http_requests_total counter")
	for _, method := range methods {
		_, _ = fmt.Fprintf(w, "http_requests_total{method=\"%s\"} %d\n", method, m.requests[method])
	}
	_, _ = fmt.Fprintln(w, "# HELP http_errors_total HTTP responses with status 4xx or 5xx.")
	_, _ = fmt.Fprintln(w, "# TYPE http_errors_total counter")
	for _, method := range methods {
		_, _ = fmt.Fprintf(w, "http_errors_total{method=\"%s\"} %d\n", method, m.errors[method])
	}
	_, _ = fmt.Fprintln(w, "# HELP http_request_duration_seconds_sum Sum of HTTP request durations.")
	_, _ = fmt.Fprintln(w, "# TYPE http_request_duration_seconds_sum counter")
	for _, method := range methods {
		_, _ = fmt.Fprintf(w, "http_request_duration_seconds_sum{method=\"%s\"} %g\n", method, m.duration[method])
	}
	_, _ = fmt.Fprintln(w, "# HELP http_request_duration_seconds_count Number of measured HTTP request durations.")
	_, _ = fmt.Fprintln(w, "# TYPE http_request_duration_seconds_count counter")
	for _, method := range methods {
		_, _ = fmt.Fprintf(w, "http_request_duration_seconds_count{method=\"%s\"} %d\n", method, m.requests[method])
	}
	names := make([]string, 0, len(m.gauges))
	for name := range m.gauges {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		_, _ = fmt.Fprintf(w, "%s %g\n", name, m.gauges[name])
	}
	counters := make([]string, 0, len(m.counters))
	for name := range m.counters {
		counters = append(counters, name)
	}
	sort.Strings(counters)
	for _, name := range counters {
		_, _ = fmt.Fprintf(w, "%s_total %d\n", name, m.counters[name])
	}
	observations := make([]string, 0, len(m.observations))
	for name := range m.observations {
		observations = append(observations, name)
	}
	sort.Strings(observations)
	for _, name := range observations {
		_, _ = fmt.Fprintf(w, "%s_sum %g\n", name, m.observations[name])
		_, _ = fmt.Fprintf(w, "%s_count %d\n", name, m.observationCounts[name])
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(status int) {
	if w.wrote {
		return
	}
	w.status = status
	w.wrote = true
	w.ResponseWriter.WriteHeader(status)
}
func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func validMetricName(v string) bool {
	if v == "" {
		return false
	}
	for i, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == ':' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}
func safeLabel(v string) string { return strings.ReplaceAll(strings.ReplaceAll(v, "\n", ""), "\"", "") }
