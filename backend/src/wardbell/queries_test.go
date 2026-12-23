package wardbell

import (
	"strings"
	"testing"
)

func TestDefaultQueriesValid(t *testing.T) {
	queries, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	signalCount := 0
	for _, family := range cfg.FamilyOrder {
		signalCount += len(cfg.Families[family])
	}
	if len(queries.Signals) != signalCount {
		t.Fatalf("signals = %d, want %d", len(queries.Signals), signalCount)
	}
	if len(queries.Families) != len(cfg.FamilyOrder) {
		t.Fatalf("families = %d, want %d", len(queries.Families), len(cfg.FamilyOrder))
	}
	for id, query := range queries.Signals {
		if !strings.Contains(RenderQuery(query.Value, "15m"), "openward_") {
			t.Fatalf("signal %q value query does not reference an OpenWard metric", id)
		}
	}
}

func TestQueryValidationFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*QueryConfig)
	}{
		{name: "placeholders false", mutate: func(q *QueryConfig) { q.Placeholders = false }},
		{name: "empty history", mutate: func(q *QueryConfig) { q.History = "" }},
		{name: "history without window", mutate: func(q *QueryConfig) { q.History = "count_over_time(up[7d])" }},
		{name: "history without 7d", mutate: func(q *QueryConfig) { q.History = "count_over_time(up[7d:{{window}}])" }},
		{name: "empty history job", mutate: func(q *QueryConfig) { q.HistoryJob = "" }},
		{name: "history job with quote", mutate: func(q *QueryConfig) { q.HistoryJob = `openward"} or up{x="` }},
		{name: "history job with space", mutate: func(q *QueryConfig) { q.HistoryJob = "open ward" }},
		{name: "history without job placeholder", mutate: func(q *QueryConfig) { q.History = "min(count_over_time(up[7d]) / count_over_time(up[{{window}}]))" }},
		{name: "missing signal", mutate: func(q *QueryConfig) { delete(q.Signals, "service_down") }},
		{name: "extra signal", mutate: func(q *QueryConfig) {
			q.Signals["bogus"] = SignalQueries{Value: "1", BaselineMedian: "1", FiresInBaseline: "1"}
		}},
		{name: "empty value query", mutate: func(q *QueryConfig) { v := q.Signals["service_down"]; v.Value = " "; q.Signals["service_down"] = v }},
		{name: "unknown placeholder", mutate: func(q *QueryConfig) {
			v := q.Signals["service_down"]
			v.Value = "up[{{range}}]"
			q.Signals["service_down"] = v
		}},
		{name: "baseline query without window step", mutate: func(q *QueryConfig) {
			v := q.Signals["service_down"]
			v.BaselineMedian = "quantile_over_time(0.5, (1)[7d:5m])"
			q.Signals["service_down"] = v
		}},
		{name: "fires query without window step", mutate: func(q *QueryConfig) {
			v := q.Signals["service_down"]
			v.FiresInBaseline = "count_over_time(((1) > 0)[7d:5m])"
			q.Signals["service_down"] = v
		}},
		{name: "missing family", mutate: func(q *QueryConfig) { delete(q.Families, "host_stress") }},
		{name: "extra family", mutate: func(q *QueryConfig) { q.Families["bogus"] = FamilyQueries{PeersInvolved: "1", Samples: "1"} }},
		{name: "empty peers query", mutate: func(q *QueryConfig) { v := q.Families["lateral"]; v.PeersInvolved = ""; q.Families["lateral"] = v }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			queries, err := DefaultQueries()
			if err != nil {
				t.Fatalf("DefaultQueries: %v", err)
			}
			tc.mutate(&queries)
			if err := queries.Validate(); err == nil {
				t.Fatal("Validate() error = nil, want error")
			}
		})
	}
}

func TestLoadQueriesStrictJSON(t *testing.T) {
	raw := string(defaultQueriesJSON)
	unknown := strings.Replace(raw, "{", `{"unknown": true,`, 1)
	for _, input := range []string{unknown, "{", raw + " {}", ""} {
		if _, err := LoadQueries([]byte(input)); err == nil {
			t.Fatalf("LoadQueries(%q) error = nil, want error", input[:min(len(input), 20)])
		}
	}
}

func TestSummaryFromScoreMatchesVerifierSummary(t *testing.T) {
	window := goldenWindow(obs("lateral_drop_guest_to_all", 6.2972))
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	input, err := BuildVerifierInput(window, output, []string{"admin"})
	if err != nil {
		t.Fatalf("BuildVerifierInput: %v", err)
	}
	if got, want := SummaryFromScore(window, output), input.Summary(); got != want {
		t.Fatalf("SummaryFromScore = %q, want %q", got, want)
	}
}

func TestLoadQueriesRejectsDuplicateSignalIDs(t *testing.T) {
	entry := `{"value":"1","baseline_median":"quantile_over_time(0.5, (1)[7d:{{window}}])","fires_in_baseline":"count_over_time(((1) > 0)[7d:{{window}}])"}`
	raw := `{"placeholders":true,"signals":{"service_down":` + entry + `,"service_down":` + entry + `},"families":{}}`
	_, err := LoadQueries([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("LoadQueries duplicate signal key error = %v, want duplicate error", err)
	}
	raw = `{"placeholders":true,"signals":{},"families":{"lateral":{"peers_involved":"1","samples":"1"},"lateral":{"peers_involved":"1","samples":"1"}}}`
	_, err = LoadQueries([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("LoadQueries duplicate family key error = %v, want duplicate error", err)
	}
}

func TestHistoryQueryJobSelector(t *testing.T) {
	queries, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	if queries.HistoryJob != "openward" {
		t.Fatalf("history_job = %q, want openward", queries.HistoryJob)
	}
	rendered := RenderHistoryQuery(queries.History, "15m", queries.HistoryJob)
	if !strings.Contains(rendered, `up{job="openward"}`) {
		t.Fatalf("history query = %q, want job-scoped up selector", rendered)
	}
	if strings.Contains(rendered, "{{") || strings.Contains(rendered, "}}") {
		t.Fatalf("history query still has placeholders: %q", rendered)
	}
	// Rendering quotes the label so even an unvalidated value cannot inject.
	injected := RenderHistoryQuery(queries.History, "15m", `openward"} or up{x="`)
	if !strings.Contains(injected, `job="openward\"} or up{x=\""`) {
		t.Fatalf("escaped history query = %q", injected)
	}
}

func TestDiskUsedHighUsesConstantLevelFloor(t *testing.T) {
	queries, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	disk := queries.Signals["disk_used_high"]
	if disk.BaselineMedian != "vector(0.7)" {
		t.Fatalf("disk_used_high baseline_median = %q, want vector(0.7)", disk.BaselineMedian)
	}
	if strings.Contains(disk.BaselineMedian, "quantile_over_time") {
		t.Fatalf("disk_used_high still uses a rolling median: %q", disk.BaselineMedian)
	}
	for _, bad := range []string{"vector(0.69)", "quantile_over_time(0.5, (max(openward_host_disk_used_ratio))[7d:{{window}}])"} {
		mutated, err := DefaultQueries()
		if err != nil {
			t.Fatalf("DefaultQueries: %v", err)
		}
		entry := mutated.Signals["disk_used_high"]
		entry.BaselineMedian = bad
		mutated.Signals["disk_used_high"] = entry
		if err := mutated.Validate(); err == nil {
			t.Fatalf("disk_used_high baseline_median %q accepted", bad)
		}
	}
}

func TestAdminDesktopNewEndpointQueryFilters(t *testing.T) {
	queries, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	if _, ok := queries.Signals["admin_new_endpoint"]; ok {
		t.Fatal("old admin_new_endpoint signal still present")
	}
	desktop, ok := queries.Signals["admin_desktop_new_endpoint"]
	if !ok {
		t.Fatal("admin_desktop_new_endpoint signal missing")
	}
	for field, expression := range map[string]string{
		"value":             desktop.Value,
		"baseline_median":   desktop.BaselineMedian,
		"fires_in_baseline": desktop.FiresInBaseline,
	} {
		if !strings.Contains(expression, `zone="admin"`) {
			t.Fatalf("admin_desktop_new_endpoint %s = %q, want zone admin selector", field, expression)
		}
		if !strings.Contains(expression, `device_type=~"desktop|unknown"`) {
			t.Fatalf("admin_desktop_new_endpoint %s = %q, want desktop|unknown device_type selector", field, expression)
		}
	}
	aggregate := queries.Signals["new_endpoint"]
	for field, expression := range map[string]string{
		"value":             aggregate.Value,
		"baseline_median":   aggregate.BaselineMedian,
		"fires_in_baseline": aggregate.FiresInBaseline,
	} {
		if strings.Contains(expression, "device_type") {
			t.Fatalf("new_endpoint %s = %q must remain aggregate without a device_type filter", field, expression)
		}
	}
}

func TestOffenderQueryValidation(t *testing.T) {
	queries, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	if queries.Offenders.IdentityPeers == "" || queries.Offenders.IdentityEndpoints == "" || queries.Offenders.DataMovementPeers == "" {
		t.Fatalf("offender queries are incomplete: %+v", queries.Offenders)
	}
	for name, expression := range map[string]string{
		"identity_peers":            queries.Offenders.IdentityPeers,
		"identity_endpoint_history": queries.Offenders.IdentityEndpointHistory,
		"identity_endpoint_flaps":   queries.Offenders.IdentityEndpointFlaps,
		"data_movement_peers":       queries.Offenders.DataMovementPeers,
	} {
		if !strings.Contains(expression, "{{window}}") {
			t.Fatalf("offenders.%s = %q, want {{window}}", name, expression)
		}
	}
	if !strings.Contains(queries.Offenders.IdentityEndpoints, "openward_peer_endpoint_info") {
		t.Fatalf("identity_endpoints = %q, want endpoint info query", queries.Offenders.IdentityEndpoints)
	}

	if got, want := RenderQuery(queries.Offenders.IdentityEndpointHistory, "15m"), "count_over_time(openward_peer_endpoint_info[7d] offset 15m)"; got != want {
		t.Fatalf("rendered identity_endpoint_history = %q, want %q", got, want)
	}
	if got, want := RenderQuery(queries.Offenders.IdentityEndpointFlaps, "15m"), "increase(openward_peer_endpoint_flaps_total[15m])"; got != want {
		t.Fatalf("rendered identity_endpoint_flaps = %q, want %q", got, want)
	}

	tests := []struct {
		name   string
		mutate func(*QueryConfig)
	}{
		{name: "empty identity peers", mutate: func(q *QueryConfig) { q.Offenders.IdentityPeers = "" }},
		{name: "identity peers without window", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityPeers = "openward_peer_endpoint_changes_total"
		}},
		{name: "identity peers unknown placeholder", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityPeers = "openward_peer_endpoint_changes_total[{{range}}]"
		}},
		{name: "empty identity endpoints", mutate: func(q *QueryConfig) { q.Offenders.IdentityEndpoints = "" }},
		{name: "identity endpoints unknown placeholder", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityEndpoints = "openward_peer_endpoint_info{{range}}"
		}},
		{name: "empty identity endpoint history", mutate: func(q *QueryConfig) { q.Offenders.IdentityEndpointHistory = "" }},
		{name: "identity endpoint history without window", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityEndpointHistory = "count_over_time(openward_peer_endpoint_info[7d])"
		}},
		{name: "identity endpoint history unknown placeholder", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityEndpointHistory = "count_over_time(openward_peer_endpoint_info[7d] offset {{range}})"
		}},
		{name: "empty identity endpoint flaps", mutate: func(q *QueryConfig) { q.Offenders.IdentityEndpointFlaps = "" }},
		{name: "identity endpoint flaps without window", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityEndpointFlaps = "increase(openward_peer_endpoint_flaps_total[15m])"
		}},
		{name: "identity endpoint flaps unknown placeholder", mutate: func(q *QueryConfig) {
			q.Offenders.IdentityEndpointFlaps = "increase(openward_peer_endpoint_flaps_total[{{range}}])"
		}},
		{name: "empty data movement peers", mutate: func(q *QueryConfig) { q.Offenders.DataMovementPeers = "" }},
		{name: "data movement without window", mutate: func(q *QueryConfig) {
			q.Offenders.DataMovementPeers = "sum(rate(openward_peer_receive_bytes_total[15m]))"
		}},
		{name: "data movement unknown placeholder", mutate: func(q *QueryConfig) {
			q.Offenders.DataMovementPeers = "rate(openward_peer_receive_bytes_total[{{range}}])"
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mutated, err := DefaultQueries()
			if err != nil {
				t.Fatalf("DefaultQueries: %v", err)
			}
			tc.mutate(&mutated)
			if err := mutated.Validate(); err == nil {
				t.Fatal("Validate() error = nil, want error")
			}
		})
	}

	// DefaultQueries must return a copy of Offenders too.
	first, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	first.Offenders.IdentityPeers = "mutated"
	again, err := DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	if again.Offenders.IdentityPeers == "mutated" {
		t.Fatal("DefaultQueries leaked an Offenders mutation")
	}
}
