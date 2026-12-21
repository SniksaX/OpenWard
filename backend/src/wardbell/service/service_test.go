package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"openward/src/wardbell"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type fakePrometheus struct {
	mu             sync.Mutex
	responses      map[string]string
	rangeResponses map[string][]string
	status         int
	raw            []byte
	failQuery      string
	emptyQuery     string
	queryHook      func(query string) (string, bool)
	rawResponses   map[string]string
	delayQuery     string
	delay          time.Duration
	queries        []string
}

func (f *fakePrometheus) setQuery(template, window, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses[wardbell.RenderQuery(template, window)] = value
}

func (f *fakePrometheus) setSignal(queries *wardbell.QueryConfig, id, field, value string) {
	query := queries.Signals[id]
	template := query.Value
	switch field {
	case "baseline":
		template = query.BaselineMedian
	case "fires":
		template = query.FiresInBaseline
	}
	f.setQuery(template, "15m", value)
}

func (f *fakePrometheus) recordedQueries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries...)
}

func (f *fakePrometheus) historyQuery(queries *wardbell.QueryConfig) string {
	return wardbell.RenderHistoryQuery(queries.History, "15m", queries.HistoryJob)
}

func (f *fakePrometheus) setHistoryValue(queries *wardbell.QueryConfig, token, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses[wardbell.RenderHistoryQuery(queries.History, token, queries.HistoryJob)] = value
}

func (f *fakePrometheus) setHistory(queries *wardbell.QueryConfig, value string) {
	f.setHistoryValue(queries, "15m", value)
}

func (f *fakePrometheus) failHistory(queries *wardbell.QueryConfig) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failQuery = f.historyQuery(queries)
}

func (f *fakePrometheus) emptyHistory(queries *wardbell.QueryConfig) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emptyQuery = f.historyQuery(queries)
}

func (f *fakePrometheus) setFamily(queries *wardbell.QueryConfig, family, field, value string) {
	query := queries.Families[family]
	template := query.PeersInvolved
	if field == "samples" {
		template = query.Samples
	}
	f.setQuery(template, "15m", value)
}

func (f *fakePrometheus) setRange(queries *wardbell.QueryConfig, id string, points []rangePoint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	values := make([]string, 0, len(points))
	for _, point := range points {
		values = append(values, fmt.Sprintf(`[%d,"%g"]`, point.Timestamp, point.Value))
	}
	f.rangeResponses[wardbell.RenderQuery(queries.Signals[id].Value, "15m")] = values
}

func newFakePrometheus(t *testing.T) (*httptest.Server, *fakePrometheus, *wardbell.QueryConfig) {
	t.Helper()
	queries, err := wardbell.DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	fake := &fakePrometheus{responses: make(map[string]string), rangeResponses: make(map[string][]string), rawResponses: make(map[string]string)}
	for _, signal := range queries.Signals {
		for _, template := range []string{signal.Value, signal.BaselineMedian, signal.FiresInBaseline} {
			fake.responses[wardbell.RenderQuery(template, "15m")] = "0"
		}
	}
	for _, family := range queries.Families {
		fake.responses[wardbell.RenderQuery(family.PeersInvolved, "15m")] = "1"
		fake.responses[wardbell.RenderQuery(family.Samples, "15m")] = "15"
	}
	fake.responses[fake.historyQuery(&queries)] = "672"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/query_range" {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			query := r.URL.Query().Get("query")
			fake.queries = append(fake.queries, query)
			points, ok := fake.rangeResponses[query]
			if !ok {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[%s]}]}}`, strings.Join(points, ","))
			return
		}
		if r.URL.Path != "/api/v1/query" {
			http.NotFound(w, r)
			return
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		query := r.URL.Query().Get("query")
		fake.queries = append(fake.queries, query)
		if fake.delayQuery != "" && query == fake.delayQuery {
			time.Sleep(fake.delay)
		}
		if fake.status != 0 {
			w.WriteHeader(fake.status)
			_, _ = w.Write([]byte(`{"status":"error"}`))
			return
		}
		if fake.raw != nil {
			_, _ = w.Write(fake.raw)
			return
		}
		if fake.failQuery != "" && query == fake.failQuery {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"status":"error"}`))
			return
		}
		if fake.emptyQuery != "" && query == fake.emptyQuery {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
			return
		}
		if raw, ok := fake.rawResponses[query]; ok {
			_, _ = w.Write([]byte(raw))
			return
		}
		if fake.queryHook != nil {
			if hooked, ok := fake.queryHook(query); ok {
				fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"%s"]}]}}`, hooked)
				return
			}
		}
		value := fake.responses[query]
		if value == "" {
			value = "0"
		}
		fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"%s"]}]}}`, value)
	}))
	t.Cleanup(server.Close)
	return server, fake, &queries
}

type postedAlert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	EndsAt      string            `json:"endsAt"`
}

type fakeAlertmanager struct {
	mu       sync.Mutex
	alerts   []postedAlert
	fail     bool
	failNext int
}

func newFakeAlertmanager(t *testing.T) (*httptest.Server, *fakeAlertmanager) {
	t.Helper()
	fake := &fakeAlertmanager{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/alerts" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if fake.fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if fake.failNext > 0 {
			fake.failNext--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var alerts []postedAlert
		if err := json.NewDecoder(r.Body).Decode(&alerts); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fake.alerts = append(fake.alerts, alerts...)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	return server, fake
}

func (f *fakeAlertmanager) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.alerts)
}

func (f *fakeAlertmanager) last(t *testing.T) postedAlert {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.alerts) == 0 {
		t.Fatal("no alerts posted")
	}
	return f.alerts[len(f.alerts)-1]
}

func (f *fakeAlertmanager) all() []postedAlert {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]postedAlert(nil), f.alerts...)
}

func (f *fakeAlertmanager) setFail(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = value
}

func (f *fakeAlertmanager) failNextPosts(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext = count
}

type staticVerifier struct {
	raw []byte
	err error
}

func (v staticVerifier) Verify(context.Context, wardbell.Window, wardbell.Output) ([]byte, error) {
	return v.raw, v.err
}

func newTestService(t *testing.T, promURL, amURL string, clock *testClock, mutate func(*Config)) *Service {
	t.Helper()
	queries, err := wardbell.DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	cfg := Config{
		PrometheusURL:   promURL,
		AlertmanagerURL: amURL,
		Interval:        time.Minute,
		Window:          15 * time.Minute,
		Mode:            ModeShadow,
		Queries:         queries,
		Now:             clock.Now,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	svc, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return svc
}

func newFixtures(t *testing.T) (*Service, *fakePrometheus, *fakeAlertmanager, *wardbell.QueryConfig, *testClock) {
	t.Helper()
	promServer, prom, queries := newFakePrometheus(t)
	amServer, am := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, nil)
	return svc, prom, am, queries, clock
}

func TestOnceDryRunPostsNothing(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")

	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if !decision.DryRun || decision.Band != wardbell.BandSendDirect || decision.Posted {
		t.Fatalf("once decision = %+v, want dry-run send_direct without posting", decision)
	}
	if am.count() != 0 {
		t.Fatalf("once posted %d alerts, want 0", am.count())
	}
}

func TestTickSendDirectPostsAlert(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || !decision.Posted || decision.Action != "notify" || !decision.FloorApplied {
		t.Fatalf("decision = %+v", decision)
	}
	alert := am.last(t)
	for _, label := range []string{"alertname", "severity", "family", "band"} {
		if alert.Labels[label] == "" {
			t.Fatalf("missing label %q in %v", label, alert.Labels)
		}
	}
	if len(alert.Labels) != 4 {
		t.Fatalf("label set = %v, want closed set of four", alert.Labels)
	}
	if alert.Labels["alertname"] != "Wardbell" || alert.Labels["severity"] != "critical" || alert.Labels["family"] != "isolation_breach" || alert.Labels["band"] != "send_direct" {
		t.Fatalf("unexpected labels: %v", alert.Labels)
	}
	for _, key := range []string{"score", "confidence", "families", "peers", "summary"} {
		if alert.Annotations[key] == "" {
			t.Fatalf("missing annotation %q in %v", key, alert.Annotations)
		}
	}
	if alert.Annotations["peers"] != "p1" {
		t.Fatalf("peers annotation = %q, want p1", alert.Annotations["peers"])
	}
	for name, value := range alert.Labels {
		if strings.Contains(value, "10.200.") || strings.Contains(value, ".") && name != "alertname" && name != "severity" && name != "family" && name != "band" {
			t.Fatalf("label %q has an unexpected value %q", name, value)
		}
	}
}

func TestTickGreyFailsOpen(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "10")
	prom.setSignal(queries, "endpoint_changes", "value", "2")

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandGrey || decision.Action != "notify" || !decision.Posted {
		t.Fatalf("grey decision = %+v, want fail-open notify", decision)
	}
	if decision.VerifierFailure != wardbell.FailureError || decision.Verifier != nil {
		t.Fatalf("verifier failure = %q verdict = %v, want error and no verdict", decision.VerifierFailure, decision.Verifier)
	}
	alert := am.last(t)
	if alert.Labels["band"] != wardbell.BandGrey || alert.Labels["severity"] != "warning" || alert.Labels["family"] != "lateral" {
		t.Fatalf("grey labels = %v", alert.Labels)
	}
}

func TestTickPrometheusFailureSelfAlert(t *testing.T) {
	queries, err := wardbell.DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{name: "status 500", handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }},
		{name: "malformed json", handler: func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("not-json")) }},
		{name: "nan value", handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"NaN"]}]}}`))
		}},
		{name: "oversized", handler: func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("x", MaxResponseBytes+10)))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			promServer := httptest.NewServer(tc.handler)
			t.Cleanup(promServer.Close)
			amServer, am := newFakeAlertmanager(t)
			clock := &testClock{now: time.Unix(1700000000, 0)}
			svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) { c.Queries = queries })
			decision, err := svc.Tick(context.Background())
			if err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if !decision.SelfFailure || decision.Band != "self_failure" || !decision.Posted || decision.Action != "notify" {
				t.Fatalf("decision = %+v, want posted self-failure", decision)
			}
			alert := am.last(t)
			if alert.Labels["alertname"] != "WardbellSelfFailure" || alert.Labels["family"] != "self" || alert.Labels["band"] != "fail_open" || alert.Labels["severity"] != "warning" {
				t.Fatalf("self-failure labels = %v", alert.Labels)
			}
			if alert.Annotations["fail_open"] != "1" {
				t.Fatalf("self-failure annotations = %v", alert.Annotations)
			}
			second, err := svc.Tick(context.Background())
			if err != nil {
				t.Fatalf("second Tick: %v", err)
			}
			if !second.SelfFailure || !second.Deduplicated || second.Posted {
				t.Fatalf("second self-failure decision = %+v, want deduplicated", second)
			}
			if am.count() != 1 {
				t.Fatalf("self-failure posts = %d, want 1", am.count())
			}
			once, err := svc.Once(context.Background())
			if err != nil {
				t.Fatalf("Once: %v", err)
			}
			if !once.DryRun || !once.SelfFailure || once.Posted {
				t.Fatalf("once self-failure = %+v", once)
			}
		})
	}
}

func TestTickAlertmanagerDownRetries(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	am.setFail(true)
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Posted || !decision.PostFailure {
		t.Fatalf("decision = %+v, want post failure", decision)
	}
	if am.count() != 0 {
		t.Fatalf("alerts = %d, want 0", am.count())
	}
	am.setFail(false)
	retry, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("retry Tick: %v", err)
	}
	if !retry.Posted || retry.PostFailure {
		t.Fatalf("retry decision = %+v, want posted", retry)
	}
	if am.count() != 1 {
		t.Fatalf("alerts after retry = %d, want 1", am.count())
	}
}

func TestTickModeOffPostsNothing(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	svc.cfg.Mode = ModeOff
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || decision.Posted || decision.Action != "none" {
		t.Fatalf("off decision = %+v", decision)
	}
	if am.count() != 0 {
		t.Fatalf("off mode posted %d alerts", am.count())
	}
}

func TestShadowNeverSuppresses(t *testing.T) {
	suppress := []byte(`{"decision":"suppress","reason_code":"transient_blip","confidence":0.9}`)
	promServer, prom, queries := newFakePrometheus(t)
	prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "10")
	prom.setSignal(queries, "endpoint_changes", "value", "2")
	amServer, am := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) {
		c.Mode = ModeShadow
		c.Verifier = staticVerifier{raw: suppress}
	})
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Action != "notify" || !decision.Posted || decision.VerifierFailure != wardbell.FailureShadowMode {
		t.Fatalf("shadow decision = %+v, want notify with shadow failure", decision)
	}
	if decision.Verifier == nil || decision.Verifier.Decision != wardbell.VerifierSuppress {
		t.Fatalf("shadow verdict not preserved: %+v", decision.Verifier)
	}
	if am.count() != 1 {
		t.Fatalf("shadow posts = %d, want 1", am.count())
	}

	// Suppression is reachable only through the Decider, never from the
	// service: active mode is rejected at startup until a real verifier exists.
	proof := wardbell.Decider{Band: wardbell.BandGrey}.Decide(suppress, nil, false)
	if proof.Action != wardbell.ActionSuppress {
		t.Fatalf("direct Decider suppress = %+v, want suppress", proof)
	}
	if _, err := New(Config{Mode: ModeActive, PrometheusURL: promServer.URL, AlertmanagerURL: amServer.URL}); err == nil {
		t.Fatal("active mode must be rejected by the service until a real verifier exists")
	}
}

func TestDedupAndResolve(t *testing.T) {
	svc, prom, am, queries, clock := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")

	first, _ := svc.Tick(context.Background())
	if !first.Posted {
		t.Fatalf("first tick = %+v, want posted", first)
	}
	clock.Advance(time.Minute)
	second, _ := svc.Tick(context.Background())
	if second.Posted || !second.Deduplicated {
		t.Fatalf("second tick = %+v, want deduplicated", second)
	}
	if am.count() != 1 {
		t.Fatalf("alerts after dedup = %d, want 1", am.count())
	}
	clock.Advance(11 * time.Minute)
	third, _ := svc.Tick(context.Background())
	if !third.Posted || third.Deduplicated {
		t.Fatalf("third tick after dedup window = %+v, want posted", third)
	}
	if am.count() != 2 {
		t.Fatalf("alerts after dedup window = %d, want 2", am.count())
	}

	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "0")
	ignore1, _ := svc.Tick(context.Background())
	if ignore1.Band != wardbell.BandIgnore || ignore1.Resolved {
		t.Fatalf("first ignore tick = %+v", ignore1)
	}
	clock.Advance(time.Minute)
	ignore2, _ := svc.Tick(context.Background())
	if !ignore2.Resolved {
		t.Fatalf("second ignore tick = %+v, want resolved", ignore2)
	}
	resolved := am.last(t)
	if resolved.EndsAt == "" {
		t.Fatalf("resolved alert has no endsAt: %+v", resolved)
	}
	if resolved.Labels["band"] != wardbell.BandSendDirect || resolved.Labels["family"] != "isolation_breach" {
		t.Fatalf("resolved labels = %v, want previous alert labels", resolved.Labels)
	}
	if am.count() != 3 {
		t.Fatalf("alerts after resolve = %d, want 3", am.count())
	}

	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	again, _ := svc.Tick(context.Background())
	if !again.Posted {
		t.Fatalf("tick after resolve = %+v, want posted", again)
	}
}

func TestAlertFamilyLabelFollowsDecisiveFamily(t *testing.T) {
	tests := []struct {
		name      string
		signals   map[string]string
		wantTop   string
		wantLabel string
		wantBand  string
		wantFloor bool
	}{
		{
			name:      "lateral floor overrides the higher identity score",
			signals:   map[string]string{"lateral_drop_guest_to_all": "10", "endpoint_changes": "2", "young_peer": "1"},
			wantTop:   "identity",
			wantLabel: "lateral",
			wantBand:  wardbell.BandGrey,
			wantFloor: true,
		},
		{
			name:      "no floor uses the top identity family",
			signals:   map[string]string{"endpoint_changes": "2", "young_peer": "1", "rx_spike": "1048576"},
			wantTop:   "identity",
			wantLabel: "identity",
			wantBand:  wardbell.BandGrey,
			wantFloor: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, prom, am, queries, _ := newFixtures(t)
			for signal, value := range tc.signals {
				prom.setSignal(queries, signal, "value", value)
			}
			decision, err := svc.Tick(context.Background())
			if err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if decision.Band != tc.wantBand || decision.FloorApplied != tc.wantFloor || decision.TopFamily != tc.wantTop {
				t.Fatalf("decision = band %q floor %t top %q, want %q %t %q", decision.Band, decision.FloorApplied, decision.TopFamily, tc.wantBand, tc.wantFloor, tc.wantTop)
			}
			alert := am.last(t)
			if alert.Labels["family"] != tc.wantLabel {
				t.Fatalf("family label = %q, want %q", alert.Labels["family"], tc.wantLabel)
			}
		})
	}
}

func TestFloorEndToEnd(t *testing.T) {
	t.Run("service down hits availability floor", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "service_down", "value", "1")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || decision.TopFamily != "availability" || !decision.Posted {
			t.Fatalf("decision = %+v", decision)
		}
		alert := am.last(t)
		if alert.Labels["family"] != "availability" || alert.Labels["band"] != wardbell.BandSendDirect {
			t.Fatalf("alert labels = %v", alert.Labels)
		}
	})
	t.Run("lone scrape failure does not hit the floor", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "wireguard_scrape_failure", "value", "1")
		prom.setSignal(queries, "firewall_scrape_failure", "value", "1")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.FloorApplied || decision.Band != wardbell.BandIgnore || decision.Posted {
			t.Fatalf("decision = %+v, want ignore without floor", decision)
		}
		if am.count() != 0 {
			t.Fatalf("alerts = %d, want 0", am.count())
		}
	})
}

func TestConfigFromEnvValidation(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	cfg, err := ConfigFromEnv(env(map[string]string{}))
	if err != nil {
		t.Fatalf("ConfigFromEnv defaults: %v", err)
	}
	if cfg.PrometheusURL != DefaultPrometheusURL || cfg.AlertmanagerURL != DefaultAlertmanagerURL || cfg.Interval != DefaultInterval || cfg.Window != DefaultWindow || cfg.Mode != ModeShadow || !cfg.MaintenanceUntil.IsZero() {
		t.Fatalf("defaults = %+v", cfg)
	}
	cfg, err = ConfigFromEnv(env(map[string]string{
		"WARDBELL_PROMETHEUS_URL":    "https://prom.example.invalid:9090",
		"WARDBELL_ALERTMANAGER_URL":  "http://127.0.0.1:9999",
		"WARDBELL_INTERVAL":          "30s",
		"WARDBELL_WINDOW":            "5m",
		"WARDBELL_MODE":              "shadow",
		"WARDBELL_MAINTENANCE_UNTIL": "2030-01-02T03:04:05Z",
	}))
	if err != nil {
		t.Fatalf("ConfigFromEnv custom: %v", err)
	}
	if cfg.Interval != 30*time.Second || cfg.Window != 5*time.Minute || cfg.Mode != ModeShadow || cfg.MaintenanceUntil.UTC().Format(time.RFC3339) != "2030-01-02T03:04:05Z" {
		t.Fatalf("custom config = %+v", cfg)
	}
	_, err = ConfigFromEnv(env(map[string]string{"WARDBELL_MODE": "active"}))
	if err == nil || !strings.Contains(err.Error(), "disabled until a real verifier exists") {
		t.Fatalf("active mode error = %v, want disabled-until-verifier error", err)
	}
	invalid := []map[string]string{
		{"WARDBELL_PROMETHEUS_URL": "ftp://127.0.0.1:9090"},
		{"WARDBELL_PROMETHEUS_URL": "not-a-url"},
		{"WARDBELL_ALERTMANAGER_URL": "file:///tmp/x"},
		{"WARDBELL_INTERVAL": "soon"},
		{"WARDBELL_INTERVAL": "-1s"},
		{"WARDBELL_WINDOW": "1500ms"},
		{"WARDBELL_WINDOW": "0s"},
		{"WARDBELL_MODE": "page"},
		{"WARDBELL_MODE": "active"},
		{"WARDBELL_WINDOW": "11m"},
	}
	for _, values := range invalid {
		if _, err := ConfigFromEnv(env(values)); err == nil {
			t.Fatalf("ConfigFromEnv(%v) error = nil, want error", values)
		}
	}
	// An invalid maintenance end time is not a config error; it means off.
	cfg, err = ConfigFromEnv(env(map[string]string{"WARDBELL_MAINTENANCE_UNTIL": "not-a-time"}))
	if err != nil {
		t.Fatalf("ConfigFromEnv invalid maintenance until: %v", err)
	}
	if !cfg.MaintenanceUntil.IsZero() {
		t.Fatalf("invalid maintenance until = %v, want zero", cfg.MaintenanceUntil)
	}
}

func TestServePrintsJSONLines(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	svc.cfg.Interval = 5 * time.Millisecond
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	var output strings.Builder
	if err := svc.Serve(ctx, &output); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) == 0 || lines[0] == "" {
		t.Fatal("Serve printed no decision lines")
	}
	var decision Decision
	if err := json.Unmarshal([]byte(lines[0]), &decision); err != nil {
		t.Fatalf("decision line is not JSON: %v", err)
	}
	if decision.Mode != string(ModeShadow) || decision.Band != wardbell.BandSendDirect || decision.Score <= 0 || decision.Confidence <= 0 {
		t.Fatalf("first decision old fields changed = %+v", decision)
	}
	if !decision.FloorApplied || decision.Uncalibrated || decision.TopFamily != "isolation_breach" || decision.Action != "notify" || !decision.Posted {
		t.Fatalf("first decision old fields changed = %+v", decision)
	}
	if am.count() == 0 {
		t.Fatal("serve did not post to Alertmanager")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[0]), &raw); err != nil {
		t.Fatalf("decode raw decision: %v", err)
	}
	oldKeys := []string{"mode", "band", "score", "confidence", "duration_seconds", "samples", "uncalibrated", "floor_applied", "top_family", "action", "posted"}
	for _, key := range oldKeys {
		if _, ok := raw[key]; !ok {
			t.Fatalf("old decision field %q is missing: %s", key, lines[0])
		}
	}
	if _, ok := raw["time"]; !ok {
		t.Fatalf("time is missing: %s", lines[0])
	}
	parsedTime, err := time.Parse(time.RFC3339, decision.Time)
	if err != nil {
		t.Fatalf("time is not RFC3339: %q: %v", decision.Time, err)
	}
	if !parsedTime.Equal(time.Unix(1700000000, 0)) || !strings.HasSuffix(decision.Time, "Z") {
		t.Fatalf("time = %q, want UTC tick time", decision.Time)
	}

	if _, ok := raw["families"]; !ok {
		t.Fatalf("families is missing: %s", lines[0])
	}
	var families []map[string]any
	if err := json.Unmarshal(raw["families"], &families); err != nil {
		t.Fatalf("families is not a list: %v", err)
	}
	if len(families) != 1 || len(families[0]) != 3 {
		t.Fatalf("families = %v, want one compact active family", families)
	}
	for _, key := range []string{"name", "x", "score"} {
		if _, ok := families[0][key]; !ok {
			t.Fatalf("family missing %q: %v", key, families[0])
		}
	}
	if families[0]["name"] != "isolation_breach" {
		t.Fatalf("family name = %v, want isolation_breach", families[0]["name"])
	}
	familyX, ok := families[0]["x"].(float64)
	if !ok || familyX <= 0 {
		t.Fatalf("family x = %v, want positive number", families[0]["x"])
	}
	if familyScore, ok := families[0]["score"].(float64); !ok || familyScore <= 0 {
		t.Fatalf("family score = %v, want positive number", families[0]["score"])
	}

	if _, ok := raw["signals"]; !ok {
		t.Fatalf("signals is missing: %s", lines[0])
	}
	var signals []map[string]any
	if err := json.Unmarshal(raw["signals"], &signals); err != nil {
		t.Fatalf("signals is not a list: %v", err)
	}
	if len(signals) != 1 || len(signals) != len(decision.Signals) {
		t.Fatalf("signals = %v, want one active signal", signals)
	}
	if len(signals[0]) != 7 {
		t.Fatalf("signal keys = %v, want exactly name, family, value, baseline_median, intensity, idf_norm, x", signals[0])
	}
	for _, key := range []string{"name", "family", "value", "baseline_median", "intensity", "idf_norm", "x"} {
		if _, ok := signals[0][key]; !ok {
			t.Fatalf("signal missing %q: %v", key, signals[0])
		}
	}
	if signals[0]["name"] != "mirror_drop_server_to_admin" || signals[0]["family"] != "isolation_breach" {
		t.Fatalf("signal identity = %v / %v", signals[0]["name"], signals[0]["family"])
	}
	signalX, ok := signals[0]["x"].(float64)
	if !ok || signalX <= 0 {
		t.Fatalf("signal x = %v, want positive number", signals[0]["x"])
	}
	if signals[0]["value"] != 5.0 || signals[0]["baseline_median"] != 0.0 || signals[0]["intensity"] != 1.0 || signals[0]["idf_norm"] != 1.0 {
		t.Fatalf("signal values = %v", signals[0])
	}
	if len(signals) >= 24 {
		t.Fatalf("signals contains all configured signals: %d", len(signals))
	}
	newFields, err := json.Marshal(map[string]any{"families": families, "signals": signals})
	if err != nil {
		t.Fatalf("marshal new fields: %v", err)
	}
	for _, banned := range []string{"10.200.", "203.0.", "peer_name", "p1"} {
		if strings.Contains(string(newFields), banned) {
			t.Fatalf("new log fields contain %q: %s", banned, newFields)
		}
	}
}

func TestBaselineWindowsFromWindow(t *testing.T) {
	cases := []struct {
		window time.Duration
		token  string
		want   int
	}{
		{window: 5 * time.Minute, token: "5m", want: 2016},
		{window: 15 * time.Minute, token: "15m", want: 672},
		{window: 30 * time.Minute, token: "30m", want: 336},
	}
	queries, err := wardbell.DefaultQueries()
	if err != nil {
		t.Fatalf("DefaultQueries: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.token, func(t *testing.T) {
			got, err := baselineWindows(tc.window)
			if err != nil {
				t.Fatalf("baselineWindows(%v): %v", tc.window, err)
			}
			if got != tc.want {
				t.Fatalf("baselineWindows(%v) = %d, want %d", tc.window, got, tc.want)
			}
			for _, id := range []string{"service_down", "mirror_drop_server_to_admin"} {
				median := wardbell.RenderQuery(queries.Signals[id].BaselineMedian, tc.token)
				if !strings.Contains(median, "[7d:"+tc.token+"]") {
					t.Fatalf("signal %q baseline_median = %q, want [7d:%s] subquery step", id, median, tc.token)
				}
				fires := wardbell.RenderQuery(queries.Signals[id].FiresInBaseline, tc.token)
				if !strings.Contains(fires, "[7d:"+tc.token+"]") {
					t.Fatalf("signal %q fires_in_baseline = %q, want [7d:%s] subquery step", id, fires, tc.token)
				}
			}

			promServer, prom, queryConfig := newFakePrometheus(t)
			prom.setHistoryValue(queryConfig, tc.token, "100000")
			amServer, _ := newFakeAlertmanager(t)
			clock := &testClock{now: time.Unix(1700000000, 0)}
			svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) {
				c.Window = tc.window
				c.Queries = *queryConfig
			})
			window, _, err := svc.collectWindow(context.Background())
			if err != nil {
				t.Fatalf("collectWindow: %v", err)
			}
			if window.DurationSeconds != int(tc.window.Seconds()) || window.Minutes != int(tc.window/time.Minute) {
				t.Fatalf("window = %ds / %dmin, want %v", window.DurationSeconds, window.Minutes, tc.window)
			}
			for _, signal := range window.Signals {
				if signal.BaselineWindows != tc.want {
					t.Fatalf("signal %q baseline windows = %d, want %d", signal.ID, signal.BaselineWindows, tc.want)
				}
			}
		})
	}
	if _, err := baselineWindows(11 * time.Minute); err == nil {
		t.Fatal("baselineWindows(11m) error = nil, want non-dividing window error")
	}
}

func TestBaselineWindowsCappedByAvailableHistory(t *testing.T) {
	svc, prom, _, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	baseline := func() int {
		t.Helper()
		window, _, err := svc.collectWindow(context.Background())
		if err != nil {
			t.Fatalf("collectWindow: %v", err)
		}
		for _, signal := range window.Signals {
			if signal.BaselineWindows != window.Signals[0].BaselineWindows {
				t.Fatalf("inconsistent baseline windows: %+v", window.Signals)
			}
		}
		return window.Signals[0].BaselineWindows
	}
	step := func(value string, want int) {
		t.Helper()
		prom.setHistory(queries, value)
		if got := baseline(); got != want {
			t.Fatalf("history %q baseline windows = %d, want %d", value, got, want)
		}
	}
	step("672", 672)
	step("9999", 672)
	step("10", 10)
	step("10.9", 10)
	step("0", 0)

	// With no usable history the isolation signal still hits its floor through
	// the uncalibrated idf floor.
	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || decision.Score <= 0 || !decision.FloorApplied || !decision.Uncalibrated {
		t.Fatalf("no-history decision = %+v, want uncalibrated send_direct with floor", decision)
	}
}

func TestServiceMaintenanceSuppressesAvailabilityFloor(t *testing.T) {
	promServer, prom, queries := newFakePrometheus(t)
	amServer, am := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) {
		c.MaintenanceUntil = clock.Now().Add(time.Hour)
	})
	prom.setSignal(queries, "service_down", "value", "1")
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandIgnore || decision.FloorApplied || decision.Posted {
		t.Fatalf("maintenance availability decision = %+v, want ignore without floor", decision)
	}
	if am.count() != 0 {
		t.Fatalf("alerts = %d, want 0", am.count())
	}
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	decision, err = svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick isolation: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || !decision.Posted {
		t.Fatalf("maintenance isolation decision = %+v, want send_direct floor", decision)
	}
}

func TestUncalibratedHistoryKeepsFloorSignals(t *testing.T) {
	t.Run("zero history with mirror drop is send_direct", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || !decision.Uncalibrated || !decision.Posted {
			t.Fatalf("decision = %+v, want uncalibrated send_direct posted", decision)
		}
		alert := am.last(t)
		if alert.Labels["alertname"] != "Wardbell" || alert.Labels["family"] != "isolation_breach" || alert.Labels["band"] != wardbell.BandSendDirect {
			t.Fatalf("labels = %v", alert.Labels)
		}
		if alert.Annotations["uncalibrated"] != "true" || !strings.Contains(alert.Annotations["summary"], "uncalibrated=true") {
			t.Fatalf("annotations = %v, want uncalibrated true in annotation and summary", alert.Annotations)
		}
	})

	t.Run("zero history with lateral is grey", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "10")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandGrey || !decision.FloorApplied || decision.Score <= 0 || !decision.Posted || !decision.Uncalibrated {
			t.Fatalf("decision = %+v, want uncalibrated grey lateral floor", decision)
		}
		if am.count() != 1 {
			t.Fatalf("alerts = %d, want 1", am.count())
		}
	})

	t.Run("history query failure with mirror drop is send_direct", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.failHistory(queries)
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || !decision.Uncalibrated || !decision.Posted {
			t.Fatalf("decision = %+v, want uncalibrated send_direct posted", decision)
		}
		alerts := am.all()
		if len(alerts) != 2 {
			t.Fatalf("alerts = %d, want history self-failure plus normal alert", len(alerts))
		}
		historyAlert := alerts[0]
		if historyAlert.Labels["alertname"] != "WardbellSelfFailure" || historyAlert.Labels["severity"] != "warning" || historyAlert.Labels["family"] != "history" || historyAlert.Labels["band"] != "fail_open" {
			t.Fatalf("history alert labels = %v", historyAlert.Labels)
		}
		alert := alerts[1]
		if alert.Labels["alertname"] != "Wardbell" || alert.Labels["family"] != "isolation_breach" {
			t.Fatalf("labels = %v, want normal Wardbell alert last", alert.Labels)
		}
		if alert.Annotations["uncalibrated"] != "true" || !strings.Contains(alert.Annotations["summary"], "uncalibrated=true") {
			t.Fatalf("annotations = %v", alert.Annotations)
		}
	})

	t.Run("empty history with mirror drop is send_direct", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.emptyHistory(queries)
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || !decision.Uncalibrated || !decision.Posted {
			t.Fatalf("decision = %+v, want uncalibrated send_direct posted", decision)
		}
		if am.count() != 1 {
			t.Fatalf("alerts = %d, want 1", am.count())
		}
	})

	t.Run("zero history with availability floor signal is send_direct", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		prom.setSignal(queries, "service_down", "value", "1")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || !decision.Uncalibrated || !decision.Posted {
			t.Fatalf("decision = %+v, want uncalibrated availability send_direct", decision)
		}
		alert := am.last(t)
		if alert.Labels["family"] != "availability" || alert.Annotations["uncalibrated"] != "true" {
			t.Fatalf("alert = %+v", alert)
		}
	})
}

func TestHistorySelectorIgnoresUnrelatedTarget(t *testing.T) {
	promServer, prom, queries := newFakePrometheus(t)
	history := wardbell.RenderHistoryQuery(queries.History, "15m", queries.HistoryJob)
	if !strings.Contains(history, `up{job="openward"}`) {
		t.Fatalf("history query = %q, want OpenWard job selector", history)
	}
	prom.mu.Lock()
	prom.queryHook = func(query string) (string, bool) {
		if strings.Contains(query, "count_over_time(up") {
			if strings.Contains(query, `job="openward"`) {
				return "672", true
			}
			// An unfiltered history query would include a newer unrelated
			// target and shrink the available window count.
			return "1", true
		}
		return "", false
	}
	prom.mu.Unlock()
	amServer, _ := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, nil)
	window, _, err := svc.collectWindow(context.Background())
	if err != nil {
		t.Fatalf("collectWindow: %v", err)
	}
	for _, signal := range window.Signals {
		if signal.BaselineWindows != 672 {
			t.Fatalf("signal %q baseline windows = %d, want 672 despite a newer unrelated target", signal.ID, signal.BaselineWindows)
		}
	}
}

func TestMaintenanceExpiry(t *testing.T) {
	promServer, prom, queries := newFakePrometheus(t)
	amServer, _ := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	until := clock.Now().Add(10 * time.Minute)
	svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) {
		c.MaintenanceUntil = until
	})
	prom.setSignal(queries, "service_down", "value", "1")
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick before expiry: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || !decision.FloorApplied || decision.TopFamily != "isolation_breach" {
		t.Fatalf("before expiry decision = %+v, want only isolation_breach to alert", decision)
	}

	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "0")
	clock.Advance(10 * time.Minute)
	decision, err = svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick at expiry: %v", err)
	}
	if decision.TopFamily != "availability" || decision.Band != wardbell.BandSendDirect || !decision.FloorApplied {
		t.Fatalf("at expiry decision = %+v, want availability floor active once now >= until", decision)
	}

	// A maintenance window that is already in the past is off from the start.
	promServer2, prom2, queries2 := newFakePrometheus(t)
	amServer2, am2 := newFakeAlertmanager(t)
	clock2 := &testClock{now: time.Unix(1700000000, 0)}
	svc2 := newTestService(t, promServer2.URL, amServer2.URL, clock2, func(c *Config) {
		c.MaintenanceUntil = clock2.Now().Add(-time.Minute)
	})
	prom2.setSignal(queries2, "service_down", "value", "1")
	pastDecision, err := svc2.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick past until: %v", err)
	}
	if pastDecision.Band != wardbell.BandSendDirect || !pastDecision.FloorApplied || pastDecision.TopFamily != "availability" || !pastDecision.Posted {
		t.Fatalf("past until decision = %+v, want availability floor active", pastDecision)
	}
	if am2.count() != 1 {
		t.Fatalf("past until alerts = %d, want 1", am2.count())
	}
}

func TestSelfFailureNeverSuppressedByMaintenance(t *testing.T) {
	promServer, prom, queries := newFakePrometheus(t)
	amServer, am := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) {
		c.MaintenanceUntil = clock.Now().Add(time.Hour)
	})
	_ = queries
	prom.mu.Lock()
	prom.status = http.StatusInternalServerError
	prom.mu.Unlock()
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if !decision.SelfFailure || !decision.Posted || decision.Band != "self_failure" {
		t.Fatalf("self-failure decision = %+v, want posted self-failure during maintenance", decision)
	}
	alert := am.last(t)
	if alert.Labels["alertname"] != "WardbellSelfFailure" || alert.Labels["family"] != "self" || alert.Labels["band"] != "fail_open" {
		t.Fatalf("self-failure labels = %v", alert.Labels)
	}
	if am.count() != 1 {
		t.Fatalf("self-failure alerts = %d, want 1", am.count())
	}
}

func TestOnceIncludesContributingDetails(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if !decision.DryRun || decision.Band != wardbell.BandSendDirect || decision.FloorFamily != "isolation_breach" || !decision.FloorApplied {
		t.Fatalf("decision = %+v, want dry-run send_direct with isolation floor", decision)
	}
	if len(decision.Families) != 1 {
		t.Fatalf("families = %+v, want one contributing family", decision.Families)
	}
	family := decision.Families[0]
	if family.ID != "isolation_breach" || family.X <= 0 || family.Score <= 0 {
		t.Fatalf("family = %+v, want positive isolation_breach", family)
	}
	if len(family.Signals) != 1 {
		t.Fatalf("signals = %+v, want one contributing signal", family.Signals)
	}
	signal := family.Signals[0]
	if signal.ID != "mirror_drop_server_to_admin" || signal.Value != 5 || signal.BaselineMedian != 0 || signal.Intensity != 1 || signal.Idf <= 0 {
		t.Fatalf("signal = %+v, want raw value plus idf and intensity", signal)
	}
	if _, err := time.Parse(time.RFC3339, decision.Time); err != nil {
		t.Fatalf("once time is not RFC3339: %q: %v", decision.Time, err)
	}
	if len(decision.Signals) != 1 || decision.Signals[0].Name != "mirror_drop_server_to_admin" || decision.Signals[0].Family != "isolation_breach" || decision.Signals[0].X <= 0 {
		t.Fatalf("once signals = %+v, want one active mirror signal", decision.Signals)
	}
	encoded, err := json.Marshal(decision)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{`"mode"`, `"time"`, `"dry_run"`, `"band"`, `"score"`, `"confidence"`, `"uncalibrated"`, `"floor_applied"`, `"floor_family"`, `"top_family"`, `"action"`, `"families"`, `"signals"`, `"value"`, `"baseline_median"`, `"idf"`, `"intensity"`} {
		if !strings.Contains(string(encoded), key) {
			t.Fatalf("dry-run JSON missing %s: %s", key, encoded)
		}
	}
	if strings.Contains(string(encoded), "10.200") || strings.Contains(string(encoded), "peer_name") {
		t.Fatalf("dry-run JSON leaks peer identity: %s", encoded)
	}
	for _, oldFragment := range []string{`"id":"isolation_breach"`, `"id":"mirror_drop_server_to_admin"`} {
		if !strings.Contains(string(encoded), oldFragment) {
			t.Fatalf("dry-run JSON lost old field %s: %s", oldFragment, encoded)
		}
	}
	if am.count() != 0 {
		t.Fatalf("once posted %d alerts", am.count())
	}
}

func TestOnceIgnoreOmitsContributingDetails(t *testing.T) {
	svc, _, _, _, _ := newFixtures(t)
	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if decision.Band != wardbell.BandIgnore || decision.FloorFamily != "" || len(decision.Families) != 0 {
		t.Fatalf("decision = %+v, want ignore with no contributing families or floor", decision)
	}
}

func TestOnceUncalibratedIncludesFloorAndSignalDetails(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setHistory(queries, "0")
	prom.setSignal(queries, "service_down", "value", "1")
	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if !decision.Uncalibrated || !decision.FloorApplied || decision.FloorFamily != "availability" || decision.Band != wardbell.BandSendDirect {
		t.Fatalf("decision = %+v, want uncalibrated availability send_direct", decision)
	}
	if len(decision.Families) != 1 || decision.Families[0].ID != "availability" || len(decision.Families[0].Signals) != 1 {
		t.Fatalf("families = %+v, want availability with one signal", decision.Families)
	}
	signal := decision.Families[0].Signals[0]
	if signal.ID != "service_down" || signal.Value != 1 || signal.Idf != 0 || signal.IDFNorm != 1.0 || signal.Intensity != 1 {
		t.Fatalf("signal = %+v, want service_down with uncalibrated idf_norm 1.0 and raw idf 0", signal)
	}
	if am.count() != 0 {
		t.Fatalf("once posted %d alerts", am.count())
	}
}

func TestHistoryFailureAlertErrorRecoveryAndZero(t *testing.T) {
	t.Run("error posts alert, dedups, recovery resolves", func(t *testing.T) {
		svc, prom, am, queries, clock := newFixtures(t)
		prom.failHistory(queries)
		first, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick error: %v", err)
		}
		if !first.HistoryFailure {
			t.Fatalf("decision = %+v, want history_failure true", first)
		}
		if am.count() != 1 {
			t.Fatalf("alerts = %d, want 1 history failure alert", am.count())
		}
		alert := am.last(t)
		if alert.Labels["alertname"] != "WardbellSelfFailure" || alert.Labels["severity"] != "warning" || alert.Labels["family"] != "history" || alert.Labels["band"] != "fail_open" || len(alert.Labels) != 4 {
			t.Fatalf("history alert labels = %v, want closed warning self-failure set", alert.Labels)
		}
		if alert.Annotations["fail_open"] != "1" || alert.Annotations["history_failure"] != "1" {
			t.Fatalf("history alert annotations = %v", alert.Annotations)
		}

		second, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("second Tick: %v", err)
		}
		if am.count() != 1 || !second.HistoryFailure {
			t.Fatalf("alerts = %d after dedup tick, want 1; history_failure=%v", am.count(), second.HistoryFailure)
		}

		clock.Advance(11 * time.Minute)
		if _, err := svc.Tick(context.Background()); err != nil {
			t.Fatalf("repost Tick: %v", err)
		}
		if am.count() != 2 {
			t.Fatalf("alerts = %d after dedup window, want 2", am.count())
		}

		prom.mu.Lock()
		prom.failQuery = ""
		prom.mu.Unlock()
		clock.Advance(time.Minute)
		recovered, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("recovery Tick: %v", err)
		}
		if recovered.HistoryFailure {
			t.Fatalf("recovery decision = %+v, want history_failure false", recovered)
		}
		if am.count() != 3 {
			t.Fatalf("alerts = %d after recovery, want 3 with resolved alert", am.count())
		}
		resolved := am.last(t)
		if resolved.EndsAt == "" {
			t.Fatalf("resolved alert has no endsAt: %+v", resolved)
		}
		if resolved.Labels["alertname"] != "WardbellSelfFailure" || resolved.Labels["family"] != "history" || resolved.Labels["severity"] != "warning" || resolved.Labels["band"] != "fail_open" {
			t.Fatalf("resolved labels = %v, want history self-failure labels", resolved.Labels)
		}

		if _, err := svc.Tick(context.Background()); err != nil {
			t.Fatalf("post-recovery Tick: %v", err)
		}
		if am.count() != 3 {
			t.Fatalf("alerts = %d after recovery, want no extra alert", am.count())
		}
	})

	t.Run("zero history posts no alert", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !decision.Uncalibrated || decision.HistoryFailure {
			t.Fatalf("decision = %+v, want uncalibrated without history failure", decision)
		}
		if am.count() != 0 {
			t.Fatalf("zero history alerts = %d, want 0", am.count())
		}
	})

	t.Run("zero history with mirror posts only the normal alert", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandSendDirect || !decision.Posted || !decision.Uncalibrated || decision.HistoryFailure {
			t.Fatalf("decision = %+v, want uncalibrated send_direct without history failure", decision)
		}
		if am.count() != 1 {
			t.Fatalf("alerts = %d, want only the normal Wardbell alert", am.count())
		}
		if alert := am.last(t); alert.Labels["alertname"] != "Wardbell" {
			t.Fatalf("alert labels = %v, want normal Wardbell alert", alert.Labels)
		}
	})
}

func TestOnceIncludesContributingSignals(t *testing.T) {
	t.Run("send_direct", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Once(context.Background())
		if err != nil {
			t.Fatalf("Once: %v", err)
		}
		if decision.FloorFamily != "isolation_breach" || !decision.FloorApplied || decision.Uncalibrated {
			t.Fatalf("decision = %+v, want calibrated isolation floor", decision)
		}
		if len(decision.Families) != 1 || decision.Families[0].ID != "isolation_breach" {
			t.Fatalf("families = %+v, want one isolation family", decision.Families)
		}
		if len(decision.Families[0].Signals) != 1 {
			t.Fatalf("signals = %+v, want one mirror signal", decision.Families[0].Signals)
		}
		signal := decision.Families[0].Signals[0]
		if signal.ID != "mirror_drop_server_to_admin" || signal.Value != 5 || signal.BaselineMedian != 0 || signal.Intensity != 1 || signal.Group != "mirror_drop_server_to_admin" {
			t.Fatalf("signal = %+v", signal)
		}
		if signal.Idf <= 0 || signal.IDFNorm != 1 {
			t.Fatalf("idf = %v idf_norm = %v, want positive raw idf and normalized 1", signal.Idf, signal.IDFNorm)
		}
		if am.count() != 0 {
			t.Fatalf("once posted %d alerts", am.count())
		}
	})

	t.Run("endpoint group", func(t *testing.T) {
		svc, prom, _, queries, _ := newFixtures(t)
		prom.setSignal(queries, "endpoint_changes", "value", "4")
		prom.setSignal(queries, "new_endpoint", "value", "1")
		decision, err := svc.Once(context.Background())
		if err != nil {
			t.Fatalf("Once: %v", err)
		}
		if decision.Band != wardbell.BandIgnore || decision.FloorApplied || len(decision.Families) != 1 {
			t.Fatalf("decision = %+v, want ignore with identity family", decision)
		}
		identity := decision.Families[0]
		if identity.ID != "identity" || identity.X != 1 {
			t.Fatalf("identity = %+v, want x 1 from the endpoint_churn group max", identity)
		}
		if len(identity.Signals) != 2 {
			t.Fatalf("signals = %+v, want both endpoint observations", identity.Signals)
		}
		for _, signal := range identity.Signals {
			if signal.Group != "endpoint_churn" || signal.IDFNorm != 1 || signal.Idf <= 0 {
				t.Fatalf("signal = %+v, want endpoint_churn group and normalized idf", signal)
			}
		}
		if len(decision.Signals) != 2 {
			t.Fatalf("top-level signals = %+v, want the two active endpoint signals", decision.Signals)
		}
		for _, signal := range decision.Signals {
			if signal.Family != "identity" || signal.Name == "" || signal.X <= 0 {
				t.Fatalf("top-level signal = %+v, want positive identity signal", signal)
			}
		}
	})

	t.Run("uncalibrated floor", func(t *testing.T) {
		svc, prom, _, queries, _ := newFixtures(t)
		prom.setHistory(queries, "0")
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		decision, err := svc.Once(context.Background())
		if err != nil {
			t.Fatalf("Once: %v", err)
		}
		if !decision.Uncalibrated || decision.FloorFamily != "isolation_breach" || decision.Band != wardbell.BandSendDirect {
			t.Fatalf("decision = %+v, want uncalibrated isolation send_direct", decision)
		}
		signal := decision.Families[0].Signals[0]
		if signal.Idf != 0 || signal.IDFNorm != 1 || signal.Group != "mirror_drop_server_to_admin" {
			t.Fatalf("signal = %+v, want raw idf 0 and idf_norm floor 1", signal)
		}
	})
}

func TestAlertKeyChangeResolvesPrevious(t *testing.T) {
	t.Run("key change resolves the old labels then posts the new alert", func(t *testing.T) {
		svc, prom, am, queries, clock := newFixtures(t)
		prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "10")
		first, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("first Tick: %v", err)
		}
		if !first.Posted || first.Band != wardbell.BandGrey || first.Resolved {
			t.Fatalf("first decision = %+v, want posted grey without resolve", first)
		}
		firstAlert := am.last(t)
		if firstAlert.Labels["band"] != wardbell.BandGrey || firstAlert.Labels["family"] != "lateral" {
			t.Fatalf("first alert labels = %v, want grey lateral", firstAlert.Labels)
		}

		clock.Advance(5 * time.Minute)
		prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "0")
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		second, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("second Tick: %v", err)
		}
		if second.Band != wardbell.BandSendDirect || !second.Posted || second.Deduplicated || !second.Resolved || second.PostFailure {
			t.Fatalf("second decision = %+v, want posted send_direct with a successful resolve", second)
		}
		now := clock.Now()
		alerts := am.all()
		if len(alerts) != 3 {
			t.Fatalf("alerts = %d, want 3 (first firing, resolve, new firing)", len(alerts))
		}
		resolved, next := alerts[1], alerts[2]
		if resolved.EndsAt != now.UTC().Format(time.RFC3339) {
			t.Fatalf("resolved endsAt = %q, want now %q", resolved.EndsAt, now.UTC().Format(time.RFC3339))
		}
		if !reflect.DeepEqual(resolved.Labels, firstAlert.Labels) {
			t.Fatalf("resolved labels = %v, want stored old labels %v", resolved.Labels, firstAlert.Labels)
		}
		if !reflect.DeepEqual(resolved.Annotations, firstAlert.Annotations) {
			t.Fatalf("resolved annotations = %v, want stored old annotations %v", resolved.Annotations, firstAlert.Annotations)
		}
		if next.EndsAt != now.Add(PlaceholderFiringTTL).UTC().Format(time.RFC3339) {
			t.Fatalf("new alert endsAt = %q, want %q", next.EndsAt, now.Add(PlaceholderFiringTTL).UTC().Format(time.RFC3339))
		}
		if next.Labels["band"] != wardbell.BandSendDirect || next.Labels["family"] != "isolation_breach" || next.Labels["severity"] != "critical" {
			t.Fatalf("new alert labels = %v, want critical send_direct isolation_breach", next.Labels)
		}
	})

	t.Run("same key within the dedup window posts once", func(t *testing.T) {
		svc, prom, am, queries, clock := newFixtures(t)
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		first, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("first Tick: %v", err)
		}
		if !first.Posted {
			t.Fatalf("first decision = %+v, want posted", first)
		}
		clock.Advance(time.Minute)
		second, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("second Tick: %v", err)
		}
		if second.Posted || !second.Deduplicated || second.Resolved {
			t.Fatalf("second decision = %+v, want deduplicated without resolve", second)
		}
		if am.count() != 1 {
			t.Fatalf("alerts = %d, want 1", am.count())
		}
	})

	t.Run("a failed resolve does not block the new alert", func(t *testing.T) {
		svc, prom, am, queries, clock := newFixtures(t)
		prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "10")
		if _, err := svc.Tick(context.Background()); err != nil {
			t.Fatalf("first Tick: %v", err)
		}
		clock.Advance(5 * time.Minute)
		prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "0")
		prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
		am.failNextPosts(1)
		second, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("second Tick: %v", err)
		}
		if !second.Posted || !second.PostFailure || second.Resolved || second.Deduplicated {
			t.Fatalf("second decision = %+v, want posted new alert with failed resolve", second)
		}
		alerts := am.all()
		if len(alerts) != 2 {
			t.Fatalf("alerts = %d, want 2 (first firing and new firing; failed resolve not stored)", len(alerts))
		}
		next := alerts[1]
		if next.Labels["band"] != wardbell.BandSendDirect || next.Labels["family"] != "isolation_breach" {
			t.Fatalf("new alert labels = %v, want send_direct isolation_breach", next.Labels)
		}
		clock.Advance(time.Minute)
		third, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("third Tick: %v", err)
		}
		if third.Posted || !third.Deduplicated {
			t.Fatalf("third decision = %+v, want the new alert deduplicated", third)
		}
		if am.count() != 2 {
			t.Fatalf("alerts after retry = %d, want 2", am.count())
		}
	})
}

func TestAlertFamiliesAnnotationSkipsZeroScores(t *testing.T) {
	tests := []struct {
		name     string
		families []wardbell.FamilyScore
		want     string
	}{
		{
			name: "zero-score families are absent",
			families: []wardbell.FamilyScore{
				{ID: "identity", X: 2, Score: 12.5},
				{ID: "data_movement", X: 1, Score: 4.5},
				{ID: "isolation_breach", X: 0, Score: 0},
				{ID: "lateral", X: 0, Score: 0},
			},
			want: "identity=12.50,data_movement=4.50",
		},
		{
			name: "all-zero families render none",
			families: []wardbell.FamilyScore{
				{ID: "identity", X: 0, Score: 0},
				{ID: "host_stress", X: 0, Score: 0},
			},
			want: "none",
		},
		{
			name: "positive families keep the top three cap",
			families: []wardbell.FamilyScore{
				{ID: "host_stress", X: 1, Score: 5},
				{ID: "data_movement", X: 1, Score: 4},
				{ID: "identity", X: 1, Score: 3},
				{ID: "lateral", X: 1, Score: 2},
				{ID: "isolation_breach", X: 1, Score: 0},
			},
			want: "host_stress=5.00,data_movement=4.00,identity=3.00",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			window := wardbell.Window{
				Minutes:         5,
				DurationSeconds: 60,
				Samples:         1,
				PeersInvolved:   map[string]int{"identity": 6},
			}
			output := wardbell.Output{Band: wardbell.BandGrey, Families: tc.families}
			_, annotations := normalAlert(window, output)
			if annotations["families"] != tc.want {
				t.Fatalf("families annotation = %q, want %q", annotations["families"], tc.want)
			}
		})
	}
}

func TestAlertSummaryPeersMatchContributingFamilies(t *testing.T) {
	window := wardbell.Window{
		Minutes:         5,
		DurationSeconds: 60,
		Samples:         1,
		PeersInvolved:   map[string]int{"identity": 6, "host_stress": 12},
	}
	output := wardbell.Output{
		Band: wardbell.BandGrey,
		Families: []wardbell.FamilyScore{
			{ID: "identity", X: 1, Score: 9.09},
			{ID: "host_stress", X: 0, Score: 0},
		},
	}
	_, annotations := normalAlert(window, output)
	if annotations["peers"] != "p1,p2,p3,p4,p5,p6" {
		t.Fatalf("peers annotation = %q, want p1..p6", annotations["peers"])
	}
	if !strings.Contains(annotations["summary"], " peers=6 ") {
		t.Fatalf("summary = %q, want peers=6", annotations["summary"])
	}
	if strings.Contains(annotations["summary"], "peers=12") {
		t.Fatalf("summary = %q, must not count the zero host_stress family", annotations["summary"])
	}
}
