package service

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"openward/src/wardbell"
)

func historyRow(peer, endpoint string) offenderSample {
	return offenderSample{labels: map[string]string{"peer": peer, "endpoint": endpoint}, value: 1}
}

func TestBuildFacts(t *testing.T) {
	tests := []struct {
		name    string
		current string
		history []string
		flaps   []float64
		want    IdentityFact
	}{
		{
			name:    "same /16 and same port",
			current: "198.51.100.9:51820",
			history: []string{"198.51.100.1:51820", "198.51.100.2:40000", "198.51.100.2:40001", "203.0.113.5:40000"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 4},
		},
		{
			name:    "different /16 and new port",
			current: "203.0.113.9:40000",
			history: []string{"198.51.100.1:51820"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "no history",
			current: "203.0.113.9:40000",
			want:    IdentityFact{IPs7d: 1},
		},
		{
			name:    "IP already seen on another port",
			current: "198.51.100.1:40000",
			history: []string{"198.51.100.1:51820", "198.51.100.2:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownIP: true, KnownNetwork: true, IPs7d: 2},
		},
		{
			name:    "IPv6 same /32",
			current: "[2001:db8:1::1]:51820",
			history: []string{"[2001:db8:ffff::2]:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 2},
		},
		{
			// 3fff::/20 is the second IPv6 documentation range (RFC 9637).
			name:    "IPv6 different /32",
			current: "[2001:db8:1::1]:51820",
			history: []string{"[3fff:1::1]:40000"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "IPv6 never matches an IPv4 network",
			current: "[2001:db8::1]:51820",
			history: []string{"198.51.100.1:40000"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "IPv4-mapped IPv6 equals the IPv4 address",
			current: "[::ffff:198.51.100.1]:51820",
			history: []string{"198.51.100.1:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownIP: true, KnownNetwork: true, KnownPort: true, IPs7d: 1},
		},
		{
			name:    "unparsable rows are skipped",
			current: "198.51.100.1:51820",
			history: []string{"", "not-an-endpoint", "198.51.100.1", "198.51.100.2:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 2},
		},
		{
			name:    "only unparsable rows is no history",
			current: "198.51.100.1:51820",
			history: []string{"not-an-endpoint"},
			want:    IdentityFact{IPs7d: 1},
		},
		{
			name:    "flaps are rounded",
			current: "198.51.100.1:51820",
			flaps:   []float64{2.13},
			want:    IdentityFact{IPs7d: 1, Flaps: 2},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Another peer's history and flaps must never leak into these facts.
			history := []offenderSample{historyRow("other", tc.current)}
			for _, endpoint := range tc.history {
				history = append(history, historyRow("desk-one", endpoint))
			}
			flaps := []offenderSample{{labels: map[string]string{"peer": "other"}, value: 7}}
			for _, value := range tc.flaps {
				flaps = append(flaps, offenderSample{labels: map[string]string{"peer": "desk-one"}, value: value})
			}
			want := tc.want
			want.Zone, want.DeviceType = "admin", "desktop"
			facts := buildFacts([]offender{{peer: "desk-one", zone: "admin", deviceType: "desktop", endpoint: tc.current}}, history, flaps)
			if len(facts) != 1 || facts[0].peer != "desk-one" || facts[0].fact != want {
				t.Fatalf("facts = %+v, want %+v", facts, want)
			}
		})
	}
}

func TestBuildFactsSkipsUnparsableCurrentEndpointAndClosesLabels(t *testing.T) {
	facts := buildFacts([]offender{
		{peer: "desk-one", zone: "admin", deviceType: "desktop", endpoint: "not-an-endpoint"},
		{peer: "desk-two", zone: "free text", deviceType: "198.51.100.1", endpoint: "198.51.100.2:51820"},
	}, nil, nil)
	if len(facts) != 1 || facts[0].peer != "desk-two" {
		t.Fatalf("facts = %+v, want only desk-two", facts)
	}
	if facts[0].fact.Zone != "unknown" || facts[0].fact.DeviceType != "unknown" {
		t.Fatalf("fact = %+v, want unknown zone and device type", facts[0].fact)
	}
}

const (
	factsPeer    = "desk-one"
	factsCurrent = "198.51.100.77:51820"
)

// setFactsFixture activates the identity floor for one admin desktop peer with
// three prior endpoints and no flap series.
func setFactsFixture(t *testing.T, prom *fakePrometheus, queries *wardbell.QueryConfig) {
	t.Helper()
	activateAdminDesktopGrey(t, prom, queries)
	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{peerVector(factsPeer, "admin", "desktop", "1")})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{endpointVector(factsPeer, "admin", "desktop", factsCurrent, 0)})
	prom.setVector(t, queries.Offenders.IdentityEndpointHistory, []fakeVectorSample{
		endpointVector(factsPeer, "admin", "desktop", "198.51.100.1:51820", 0),
		endpointVector(factsPeer, "admin", "desktop", "198.51.100.2:40000", 0),
		endpointVector(factsPeer, "admin", "desktop", "203.0.113.5:40001", 0),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpointFlaps, nil)
}

func factsTick(t *testing.T, svc *Service) Decision {
	t.Helper()
	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	return decision
}

func factsQueryCount(prom *fakePrometheus, queries *wardbell.QueryConfig) int {
	count := 0
	for _, query := range prom.recordedQueries() {
		if query == wardbell.RenderQuery(queries.Offenders.IdentityEndpointHistory, "15m") ||
			query == wardbell.RenderQuery(queries.Offenders.IdentityEndpointFlaps, "15m") {
			count++
		}
	}
	return count
}

func TestFactsInDecisionAndMail(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	setFactsFixture(t, prom, queries)
	prom.setVector(t, queries.Offenders.IdentityEndpointFlaps, []fakeVectorSample{peerVector(factsPeer, "admin", "desktop", "2.13")})

	decision := factsTick(t, svc)
	want := []IdentityFact{{Zone: "admin", DeviceType: "desktop", HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 4, Flaps: 2}}
	if !decision.Posted || decision.IdentityFactsFailure || !reflect.DeepEqual(decision.IdentityFacts, want) {
		t.Fatalf("decision = %+v, want posted with facts %+v", decision, want)
	}
	annotation := am.last(t).Annotations["facts"]
	if annotation != "desk-one: known network, known port, 4 IPs in 7 days, 2 flaps" {
		t.Fatalf("facts annotation = %q", annotation)
	}
	if got := factsQueryCount(prom, queries); got != 2 {
		t.Fatalf("facts queries = %d, want one history and one flap query per tick", got)
	}

	// Privacy: the whole decision line carries no name, IP or port.
	line, err := json.Marshal(decision)
	if err != nil {
		t.Fatalf("marshal decision: %v", err)
	}
	for _, secret := range []string{factsPeer, "198.51", "203.0", "51820", "40000", "40001"} {
		if strings.Contains(string(line), secret) {
			t.Fatalf("decision leaks %q: %s", secret, line)
		}
	}
	t.Logf("decision line: %s", line)
	t.Logf("facts annotation: %s", annotation)
}

func TestFactsNoHistoryMail(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	setFactsFixture(t, prom, queries)
	prom.setVector(t, queries.Offenders.IdentityEndpointHistory, nil)

	decision := factsTick(t, svc)
	if len(decision.IdentityFacts) != 1 || decision.IdentityFacts[0].HistoryAvailable {
		t.Fatalf("identity facts = %+v, want one entry without history", decision.IdentityFacts)
	}
	if got, want := am.last(t).Annotations["facts"], "desk-one: no history, 1 IPs in 7 days, 0 flaps"; got != want {
		t.Fatalf("facts annotation = %q, want %q", got, want)
	}
}

func TestFactsNotQueriedForLateralFloor(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	setFactsFixture(t, prom, queries)
	prom.setSignal(queries, "admin_desktop_new_endpoint", "value", "0")
	prom.setSignal(queries, "lateral_drop_guest_to_all", "value", "100")
	prom.setSignal(queries, "lateral_drop_employee_to_servers", "value", "100")

	decision := factsTick(t, svc)
	if !decision.FloorApplied || decision.TopFamily != "lateral" || !decision.Posted {
		t.Fatalf("decision = %+v, want a posted lateral floor", decision)
	}
	if got := factsQueryCount(prom, queries); got != 0 {
		t.Fatalf("facts queries = %d, want 0", got)
	}
	if decision.IdentityFacts != nil || decision.IdentityFactsFailure {
		t.Fatalf("decision has identity facts for a lateral floor: %+v", decision)
	}
	if _, ok := am.last(t).Annotations["facts"]; ok {
		t.Fatal("facts annotation present for a lateral floor")
	}
}

func TestFactsOnDeduplicatedTick(t *testing.T) {
	svc, prom, am, queries, clock := newFixtures(t)
	setFactsFixture(t, prom, queries)
	first := factsTick(t, svc)
	posts := am.count()
	clock.Advance(time.Minute)
	second := factsTick(t, svc)
	if !second.Deduplicated || second.Posted || am.count() != posts {
		t.Fatalf("second decision = %+v with %d posts, want deduplicated and %d posts", second, am.count(), posts)
	}
	if len(second.IdentityFacts) != 1 || !reflect.DeepEqual(first.IdentityFacts, second.IdentityFacts) {
		t.Fatalf("facts = %+v then %+v, want the same entry", first.IdentityFacts, second.IdentityFacts)
	}
}

func TestFactsFailureStillPostsTheSameAlert(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	setFactsFixture(t, prom, queries)
	baseline := factsTick(t, svc)
	baselineAlert := am.last(t)

	for name, breakQuery := range map[string]func(*fakePrometheus, string){
		"query error": func(p *fakePrometheus, query string) { p.failQuery = query },
		"timeout": func(p *fakePrometheus, query string) {
			p.delayQuery = query
			p.delay = identityFactsTimeout + 300*time.Millisecond
		},
	} {
		t.Run(name, func(t *testing.T) {
			svc, prom, am, queries, _ := newFixtures(t)
			setFactsFixture(t, prom, queries)
			prom.mu.Lock()
			breakQuery(prom, wardbell.RenderQuery(queries.Offenders.IdentityEndpointHistory, "15m"))
			prom.mu.Unlock()

			decision := factsTick(t, svc)
			if !decision.Posted || decision.PostFailure || !decision.IdentityFactsFailure || decision.IdentityFacts != nil {
				t.Fatalf("decision = %+v, want a posted alert with identity_facts_failure only", decision)
			}
			alert := am.last(t)
			if _, ok := alert.Annotations["facts"]; ok {
				t.Fatalf("facts annotation present after a failure: %v", alert.Annotations)
			}
			if !reflect.DeepEqual(alert.Labels, baselineAlert.Labels) {
				t.Fatalf("labels = %v, want %v", alert.Labels, baselineAlert.Labels)
			}
			// Apart from the two facts fields the decisions are identical.
			got, want := decision, baseline
			got.IdentityFactsFailure, want.IdentityFacts = false, nil
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("decision = %+v, want %+v", got, want)
			}
		})
	}
}

func TestFormatFactsJoinsCleansAndCaps(t *testing.T) {
	if got := formatFacts(nil); got != "" {
		t.Fatalf("formatFacts(nil) = %q, want empty", got)
	}
	got := formatFacts([]peerFact{
		{peer: "desk\none", fact: IdentityFact{HistoryAvailable: true, IPs7d: 2}},
		{peer: "desk-two", fact: IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 9}},
	})
	if want := "deskone: new network, new port, 2 IPs in 7 days, 0 flaps; desk-two: known network, known port, 9 IPs in 7 days, 0 flaps"; got != want {
		t.Fatalf("formatFacts = %q, want %q", got, want)
	}
	long := formatFacts([]peerFact{{peer: strings.Repeat("a", 400)}})
	if count := utf8.RuneCountInString(long); count != maxOffendersRunes {
		t.Fatalf("facts annotation has %d characters, want %d", count, maxOffendersRunes)
	}
}
