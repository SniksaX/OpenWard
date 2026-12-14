package metrics

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// DeniedReason is the closed set of API denial reasons.
type DeniedReason string

const (
	// DeniedAdminIP is a RequireAdminIP rejection.
	DeniedAdminIP DeniedReason = "admin_ip"
	// DeniedUnauthorized is a RequireAuth rejection.
	DeniedUnauthorized DeniedReason = "unauthorized"
	// DeniedForbidden is a RequireRole rejection.
	DeniedForbidden DeniedReason = "forbidden"
	// DeniedMetricsToken is a /metrics rejection under METRICS_TOKEN.
	DeniedMetricsToken DeniedReason = "metrics_token"
)

var deniedReasons = []DeniedReason{
	DeniedAdminIP,
	DeniedUnauthorized,
	DeniedForbidden,
	DeniedMetricsToken,
}

var deniedTotals = map[DeniedReason]*atomic.Uint64{
	DeniedAdminIP:      new(atomic.Uint64),
	DeniedUnauthorized: new(atomic.Uint64),
	DeniedForbidden:    new(atomic.Uint64),
	DeniedMetricsToken: new(atomic.Uint64),
}

var loginFailureTotal atomic.Uint64

// RecordDenied increments the denial counter for a reason in the closed set.
// Unknown reasons are ignored so the label set stays closed.
func RecordDenied(reason DeniedReason) {
	if counter, ok := deniedTotals[reason]; ok {
		counter.Add(1)
	}
}

// RecordLoginFailure increments the failed login counter. It has no labels.
func RecordLoginFailure() {
	loginFailureTotal.Add(1)
}

// DeniedTotal returns the current denial count for a closed-set reason.
func DeniedTotal(reason DeniedReason) uint64 {
	if counter, ok := deniedTotals[reason]; ok {
		return counter.Load()
	}
	return 0
}

// LoginFailureTotal returns the current failed login count.
func LoginFailureTotal() uint64 {
	return loginFailureTotal.Load()
}

type denialCollector struct {
	denied *prometheus.Desc
	logins *prometheus.Desc
}

func newDenialCollector() *denialCollector {
	return &denialCollector{
		denied: prometheus.NewDesc(
			"openward_api_requests_denied_total",
			"API requests denied by the auth middlewares, by closed reason.",
			[]string{"reason"}, nil,
		),
		logins: prometheus.NewDesc(
			"openward_login_failures_total",
			"Failed login attempts; no username or IP label.",
			nil, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *denialCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.denied
	ch <- c.logins
}

// Collect implements prometheus.Collector.
func (c *denialCollector) Collect(ch chan<- prometheus.Metric) {
	for _, reason := range deniedReasons {
		ch <- prometheus.MustNewConstMetric(c.denied, prometheus.CounterValue, float64(deniedTotals[reason].Load()), string(reason))
	}
	ch <- prometheus.MustNewConstMetric(c.logins, prometheus.CounterValue, float64(loginFailureTotal.Load()))
}
