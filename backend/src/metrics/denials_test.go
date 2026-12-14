package metrics

import (
	"testing"

	dto "github.com/prometheus/client_model/go"

	"github.com/prometheus/client_golang/prometheus"
)

func TestRecordDeniedClosedSet(t *testing.T) {
	before := make(map[DeniedReason]uint64, len(deniedReasons))
	for _, reason := range deniedReasons {
		before[reason] = DeniedTotal(reason)
	}

	for _, reason := range deniedReasons {
		RecordDenied(reason)
	}
	RecordDenied(DeniedReason("other"))
	RecordDenied(DeniedReason(""))

	for _, reason := range deniedReasons {
		if got, want := DeniedTotal(reason), before[reason]+1; got != want {
			t.Fatalf("DeniedTotal(%q) = %d, want %d", reason, got, want)
		}
	}
	if got := DeniedTotal(DeniedReason("other")); got != 0 {
		t.Fatalf("unknown reason count = %d, want 0", got)
	}
}

func TestDenialCollectorLabelsAndValues(t *testing.T) {
	RecordDenied(DeniedAdminIP)
	RecordDenied(DeniedUnauthorized)
	RecordDenied(DeniedForbidden)
	RecordDenied(DeniedMetricsToken)
	RecordLoginFailure()

	registry := prometheus.NewRegistry()
	if err := registry.Register(newDenialCollector()); err != nil {
		t.Fatalf("register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	byName := make(map[string]*dto.MetricFamily, len(families))
	for _, family := range families {
		byName[family.GetName()] = family
	}

	denied, ok := byName["openward_api_requests_denied_total"]
	if !ok {
		t.Fatal("openward_api_requests_denied_total family missing")
	}
	if denied.GetType() != dto.MetricType_COUNTER {
		t.Fatalf("denied type = %v, want counter", denied.GetType())
	}
	if got := len(denied.GetMetric()); got != len(deniedReasons) {
		t.Fatalf("denied series = %d, want %d", got, len(deniedReasons))
	}
	seen := map[string]bool{}
	for _, metric := range denied.GetMetric() {
		if len(metric.GetLabel()) != 1 || metric.GetLabel()[0].GetName() != "reason" {
			t.Fatalf("denied labels = %v, want only reason", metric.GetLabel())
		}
		reason := metric.GetLabel()[0].GetValue()
		seen[reason] = true
		if got, want := metric.GetCounter().GetValue(), float64(DeniedTotal(DeniedReason(reason))); got != want {
			t.Fatalf("denied[%q] = %v, want %v", reason, got, want)
		}
	}
	for _, reason := range deniedReasons {
		if !seen[string(reason)] {
			t.Fatalf("missing closed reason %q", reason)
		}
	}

	logins, ok := byName["openward_login_failures_total"]
	if !ok {
		t.Fatal("openward_login_failures_total family missing")
	}
	if logins.GetType() != dto.MetricType_COUNTER {
		t.Fatalf("login failures type = %v, want counter", logins.GetType())
	}
	if len(logins.GetMetric()) != 1 {
		t.Fatalf("login series = %d, want 1", len(logins.GetMetric()))
	}
	if len(logins.GetMetric()[0].GetLabel()) != 0 {
		t.Fatalf("login failures must have no labels, got %v", logins.GetMetric()[0].GetLabel())
	}
	if got, want := logins.GetMetric()[0].GetCounter().GetValue(), float64(LoginFailureTotal()); got != want {
		t.Fatalf("login failures = %v, want %v", got, want)
	}
}

func TestDenialCollectorsRegisteredOnMetrics(t *testing.T) {
	m := newTestMetrics(nil, nil, nil)
	families := gatherFamilies(t, m)
	for _, name := range []string{"openward_api_requests_denied_total", "openward_login_failures_total"} {
		if _, ok := families[name]; !ok {
			t.Fatalf("%s family missing from the metrics registry", name)
		}
	}
}
