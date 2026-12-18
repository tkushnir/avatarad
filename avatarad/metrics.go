package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
)

const metricsContentType = "text/plain; version=0.0.4; charset=utf-8"

type appMetrics struct {
	renderCacheHits     atomic.Uint64
	renderCacheMisses   atomic.Uint64
	extCacheHits        atomic.Uint64
	extNegCacheHits     atomic.Uint64
	rendersTotal        atomic.Uint64
	renderErrors        atomic.Uint64
	gravatarRequests    atomic.Uint64
	gravatarErrors      atomic.Uint64
	gravatarRateLimited atomic.Uint64
	ldapRefreshTotal    atomic.Uint64
	ldapRefreshErrors   atomic.Uint64
}

var metrics appMetrics

func writePrometheusMetric(b *strings.Builder, name, help, metricType string, val uint64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n%s %d\n", name, help, name, metricType, name, val)
}

func formatPrometheusMetrics() string {
	const (
		typeCounter = "counter"
		typeGauge   = "gauge"
	)

	var ldapEntries uint64
	var ldapUpdatedUnix uint64
	if snap := ldapCache.Load(); snap != nil {
		ldapEntries = uint64(len(snap.entries))
		if ts := snap.updatedAt.Unix(); ts > 0 {
			ldapUpdatedUnix = uint64(ts)
		}
	}

	renderEntries, renderBytes := renderCache.stats()
	extEntries, extBytes := extCache.stats()

	var b strings.Builder
	writePrometheusMetric(&b, "avatarad_render_cache_hits_total",
		"Total number of rendered avatar cache hits.", typeCounter, metrics.renderCacheHits.Load())
	writePrometheusMetric(&b, "avatarad_render_cache_misses_total",
		"Total number of rendered avatar cache misses.", typeCounter, metrics.renderCacheMisses.Load())
	writePrometheusMetric(&b, "avatarad_ext_cache_hits_total",
		"Total number of external avatar cache hits.", typeCounter, metrics.extCacheHits.Load())
	writePrometheusMetric(&b, "avatarad_ext_neg_cache_hits_total",
		"Total number of negative external avatar cache hits.", typeCounter, metrics.extNegCacheHits.Load())
	writePrometheusMetric(&b, "avatarad_renders_total",
		"Total number of successful avatar renders.", typeCounter, metrics.rendersTotal.Load())
	writePrometheusMetric(&b, "avatarad_render_errors_total",
		"Total number of failed avatar renders.", typeCounter, metrics.renderErrors.Load())
	writePrometheusMetric(&b, "avatarad_gravatar_requests_total",
		"Total number of outbound Gravatar HTTP requests.", typeCounter, metrics.gravatarRequests.Load())
	writePrometheusMetric(&b, "avatarad_gravatar_errors_total",
		"Total number of failed outbound Gravatar HTTP requests.", typeCounter, metrics.gravatarErrors.Load())
	writePrometheusMetric(&b, "avatarad_gravatar_rate_limited_total",
		"Total number of Gravatar requests skipped due to rate limiting.",
		typeCounter, metrics.gravatarRateLimited.Load())
	writePrometheusMetric(&b, "avatarad_ldap_refresh_total",
		"Total number of successful LDAP snapshot refreshes.", typeCounter, metrics.ldapRefreshTotal.Load())
	writePrometheusMetric(&b, "avatarad_ldap_refresh_errors_total",
		"Total number of failed LDAP snapshot refreshes.", typeCounter, metrics.ldapRefreshErrors.Load())
	writePrometheusMetric(&b, "avatarad_ldap_entries",
		"Current number of indexed LDAP avatar hashes.", typeGauge, ldapEntries)
	writePrometheusMetric(&b, "avatarad_ldap_last_update_timestamp_seconds",
		"Unix timestamp of the last successful LDAP snapshot refresh.", typeGauge, ldapUpdatedUnix)
	writePrometheusMetric(&b, "avatarad_render_cache_entries",
		"Current number of entries in the render cache.", typeGauge, uint64(max(0, renderEntries)))
	writePrometheusMetric(&b, "avatarad_render_cache_bytes",
		"Current memory usage in bytes of the render cache.", typeGauge, uint64(max(0, renderBytes)))
	writePrometheusMetric(&b, "avatarad_ext_cache_entries",
		"Current number of entries in the external avatar cache.", typeGauge, uint64(max(0, extEntries)))
	writePrometheusMetric(&b, "avatarad_ext_cache_bytes",
		"Current memory usage in bytes of the external avatar cache.", typeGauge, uint64(max(0, extBytes)))

	return b.String()
}

func metricsHandler(w http.ResponseWriter, r *http.Request) {
	if w == nil || r == nil {
		return
	}

	writeNoCacheHeaders(w)
	writeSecurityHeaders(w)

	if !cfg.MetricsEndpointEnabled {
		w.WriteHeader(http.StatusNotFound)

		return
	}

	if !ensureReadMethod(w, r) {
		return
	}

	body := formatPrometheusMetrics()
	w.Header().Set(contentType, metricsContentType)
	w.Header().Set(contentLengthHeader, strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)

		return
	}

	if _, err := w.Write([]byte(body)); err != nil {
		currentLogger().Error("failed to write metrics response", logKeyError, err)
	}
}
