package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"openward/src/wardbell"
)

type fakeVectorSample struct {
	labels    map[string]string
	value     string
	timestamp float64
}

func (f *fakePrometheus) setVector(t *testing.T, template string, samples []fakeVectorSample) {
	t.Helper()
	results := make([]map[string]any, 0, len(samples))
	for _, sample := range samples {
		timestamp := sample.timestamp
		if timestamp == 0 {
			timestamp = 1700000000
		}
		results = append(results, map[string]any{
			"metric": sample.labels,
			"value":  []any{timestamp, sample.value},
		})
	}
	body, err := json.Marshal(map[string]any{
		"status": "success",
		"data": map[string]any{
			"resultType": "vector",
			"result":     results,
		},
	})
	if err != nil {
		t.Fatalf("marshal vector response: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rawResponses[wardbell.RenderQuery(template, "15m")] = string(body)
}

func activateAdminDesktopGrey(t *testing.T, prom *fakePrometheus, queries *wardbell.QueryConfig) {
	t.Helper()
	prom.setSignal(queries, "admin_desktop_new_endpoint", "value", "1")
}

func peerVector(peer, zone, deviceType, value string) fakeVectorSample {
	return fakeVectorSample{
		labels: map[string]string{"peer": peer, "zone": zone, "device_type": deviceType},
		value:  value,
	}
}

func endpointVector(peer, zone, deviceType, endpoint string, timestamp float64) fakeVectorSample {
	return fakeVectorSample{
		labels:    map[string]string{"peer": peer, "zone": zone, "device_type": deviceType, "endpoint": endpoint},
		value:     "1",
		timestamp: timestamp,
	}
}

func TestOffendersAnnotationFormat(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	// No floor: identity scores above the placeholder threshold and
	// data_movement is active too, so both attributed families are eligible.
	prom.setSignal(queries, "endpoint_changes", "value", "2")
	prom.setSignal(queries, "young_peer", "value", "1")
	prom.setSignal(queries, "rx_spike", "value", "1048576")

	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
		peerVector("My_phone", "admin", "mobile", "1"),
		peerVector("desk-one", "admin", "desktop", "5"),
		peerVector("desk-two", "admin", "desktop", "4"),
		peerVector("desk-three", "admin", "desktop", "3"),
		peerVector("desk-four", "admin", "desktop", "2"),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
		// An older endpoint row must not replace the current one.
		endpointVector("desk-one", "admin", "desktop", "198.51.100.99:51820", 1700000000),
		endpointVector("desk-one", "admin", "desktop", "198.51.100.11:51820", 1700000005),
		endpointVector("desk-two", "admin", "desktop", "198.51.100.12:51820", 1700000000),
		endpointVector("desk-three", "admin", "desktop", "198.51.100.13:51820", 1700000000),
		endpointVector("laptop", "admin", "desktop", "198.51.100.20:51820", 1700000000),
		endpointVector("tablet", "admin", "mobile", "198.51.100.21:51820", 1700000000),
		endpointVector("server", "admin", "unknown", "198.51.100.22:51820", 1700000000),
	})
	prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
		peerVector("laptop", "admin", "desktop", "300"),
		peerVector("tablet", "admin", "mobile", "200"),
		peerVector("server", "admin", "unknown", "100"),
		peerVector("other", "admin", "desktop", "50"),
	})

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandGrey || !decision.Posted {
		t.Fatalf("decision = %+v, want posted grey", decision)
	}
	alert := am.last(t)
	want := "identity: desk-one (admin, desktop, 198.51.100.11:51820); desk-two (admin, desktop, 198.51.100.12:51820); desk-three (admin, desktop, 198.51.100.13:51820); data_movement: laptop (admin, desktop); tablet (admin, mobile); server (admin, unknown)"
	if got := alert.Annotations["offenders"]; got != want {
		t.Fatalf("offenders annotation = %q, want %q", got, want)
	}
	if strings.Contains(alert.Annotations["offenders"], "\n") || strings.Contains(alert.Annotations["offenders"], "\r") {
		t.Fatalf("offenders annotation contains a line break: %q", alert.Annotations["offenders"])
	}
	if alert.Annotations["peers"] != "p1" {
		t.Fatalf("peers annotation = %q, want p1", alert.Annotations["peers"])
	}
}

func TestOffendersAnnotationCleansControlCharacters(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	activateAdminDesktopGrey(t, prom, queries)
	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
		peerVector("peer\none\x00", "admin\t", "desktop\n", "3"),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
		endpointVector("peer\none\x00", "admin\t", "desktop\n", "198.51.100.20:51820\r", 1700000000),
	})

	_, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	got := am.last(t).Annotations["offenders"]
	want := "identity: peerone (admin, desktop, 198.51.100.20:51820)"
	if got != want {
		t.Fatalf("offenders annotation = %q, want %q", got, want)
	}
	for _, bad := range []string{"\n", "\r", "\t", "\x00"} {
		if strings.Contains(got, bad) {
			t.Fatalf("offenders annotation contains control character %q: %q", bad, got)
		}
	}
}

func TestOffendersAnnotationTruncatesAt300Characters(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	activateAdminDesktopGrey(t, prom, queries)
	longA := strings.Repeat("a", 110)
	longB := strings.Repeat("b", 110)
	longC := strings.Repeat("c", 110)
	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
		peerVector(longA, "admin", "desktop", "3"),
		peerVector(longB, "admin", "desktop", "2"),
		peerVector(longC, "admin", "desktop", "1"),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
		endpointVector(longA, "admin", "desktop", "198.51.100.31:51820", 1700000000),
		endpointVector(longB, "admin", "desktop", "198.51.100.32:51820", 1700000000),
		endpointVector(longC, "admin", "desktop", "198.51.100.33:51820", 1700000000),
	})

	_, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	got := am.last(t).Annotations["offenders"]
	if !strings.HasPrefix(got, "identity: "+longA) {
		t.Fatalf("offenders annotation prefix = %q", got)
	}
	if count := utf8.RuneCountInString(got); count != maxOffendersRunes {
		t.Fatalf("offenders annotation has %d characters, want %d", count, maxOffendersRunes)
	}
	if strings.ContainsAny(got, "\n\r\t") {
		t.Fatalf("offenders annotation contains control characters")
	}
}

type captureVerifier struct {
	mu     sync.Mutex
	called bool
	input  wardbell.VerifierInput
	err    error
}

func (v *captureVerifier) Verify(_ context.Context, window wardbell.Window, output wardbell.Output) ([]byte, error) {
	peers := 0
	for _, count := range window.PeersInvolved {
		if count > peers {
			peers = count
		}
	}
	zones := make([]string, peers)
	for i := range zones {
		zones[i] = "admin"
	}
	input, err := wardbell.BuildVerifierInput(window, output, zones)
	v.mu.Lock()
	v.called = true
	v.input = input
	v.err = err
	v.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return nil, errors.New("capture verifier")
}

func TestOffendersPrivacyInDecisionAndVerifier(t *testing.T) {
	promServer, prom, queries := newFakePrometheus(t)
	amServer, am := newFakeAlertmanager(t)
	clock := &testClock{now: time.Unix(1700000000, 0)}
	capture := &captureVerifier{}
	svc := newTestService(t, promServer.URL, amServer.URL, clock, func(c *Config) { c.Verifier = capture })
	activateAdminDesktopGrey(t, prom, queries)

	secretPeer := "secret-admin-peer"
	secretEndpoint := "198.51.100.77:51820"
	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
		peerVector(secretPeer, "admin", "desktop", "1"),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
		endpointVector(secretPeer, "admin", "desktop", secretEndpoint, 1700000000),
	})

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if !decision.Posted || decision.Band != wardbell.BandGrey {
		t.Fatalf("decision = %+v, want posted grey", decision)
	}
	alert := am.last(t)
	if got := alert.Annotations["offenders"]; !strings.Contains(got, secretPeer) || !strings.Contains(got, secretEndpoint) {
		t.Fatalf("offenders annotation = %q, want the synthesized peer and endpoint", got)
	}
	if alert.Annotations["peers"] != "p1" {
		t.Fatalf("peers annotation = %q, want p1", alert.Annotations["peers"])
	}

	decisionJSON, err := json.Marshal(decision)
	if err != nil {
		t.Fatalf("marshal decision: %v", err)
	}
	for _, secret := range []string{secretPeer, secretEndpoint, "198.51.100.77"} {
		if strings.Contains(string(decisionJSON), secret) {
			t.Fatalf("decision JSON leaks %q: %s", secret, decisionJSON)
		}
	}
	if !capture.called {
		t.Fatal("verifier was not called")
	}
	if capture.err != nil {
		t.Fatalf("build verifier input: %v", capture.err)
	}
	verifierJSON, err := json.Marshal(capture.input)
	if err != nil {
		t.Fatalf("marshal verifier input: %v", err)
	}
	for _, secret := range []string{secretPeer, secretEndpoint, "198.51.100.77"} {
		if strings.Contains(string(verifierJSON), secret) {
			t.Fatalf("verifier input leaks %q: %s", secret, verifierJSON)
		}
	}

	for name, build := range map[string]func() (map[string]string, map[string]string){
		"self_failure":    selfFailureAlert,
		"history_failure": historyFailureAlert,
	} {
		labels, annotations := build()
		encoded, err := json.Marshal(map[string]any{"labels": labels, "annotations": annotations})
		if err != nil {
			t.Fatalf("marshal %s alert: %v", name, err)
		}
		if _, ok := annotations["offenders"]; ok {
			t.Fatalf("%s alert has an offenders annotation", name)
		}
		if strings.Contains(string(encoded), secretPeer) || strings.Contains(string(encoded), secretEndpoint) {
			t.Fatalf("%s alert leaks a synthesized peer: %s", name, encoded)
		}
	}
}

func TestOffendersFailureAndTimeoutPostAlertWithoutAnnotation(t *testing.T) {
	t.Run("query error", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		activateAdminDesktopGrey(t, prom, queries)
		prom.mu.Lock()
		prom.failQuery = wardbell.RenderQuery(queries.Offenders.IdentityPeers, "15m")
		prom.mu.Unlock()

		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !decision.Posted || decision.PostFailure {
			t.Fatalf("decision = %+v, want posted alert despite offender query error", decision)
		}
		alert := am.last(t)
		if _, ok := alert.Annotations["offenders"]; ok {
			t.Fatalf("offenders annotation present after query error: %v", alert.Annotations)
		}
	})

	t.Run("query timeout", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		activateAdminDesktopGrey(t, prom, queries)
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("desk-one", "admin", "desktop", "198.51.100.11:51820", 1700000000),
		})
		prom.mu.Lock()
		prom.delayQuery = wardbell.RenderQuery(queries.Offenders.IdentityPeers, "15m")
		prom.delay = offenderQueryTimeout + 300*time.Millisecond
		prom.mu.Unlock()

		started := time.Now()
		decision, err := svc.Tick(context.Background())
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !decision.Posted || decision.PostFailure {
			t.Fatalf("decision = %+v, want posted alert despite offender query timeout", decision)
		}
		if elapsed > offenderQueryTimeout+1500*time.Millisecond {
			t.Fatalf("Tick took %v, offender timeout was not respected", elapsed)
		}
		alert := am.last(t)
		if _, ok := alert.Annotations["offenders"]; ok {
			t.Fatalf("offenders annotation present after query timeout: %v", alert.Annotations)
		}
	})
}

func TestMobileAdminNewEndpointDoesNotFloor(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	// A mobile admin peer contributes to the aggregate new_endpoint signal,
	// but not to admin_desktop_new_endpoint.
	prom.setSignal(queries, "new_endpoint", "value", "1")

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandIgnore || decision.FloorApplied || decision.Posted {
		t.Fatalf("decision = %+v, want ignore without floor or post", decision)
	}
	if am.count() != 0 {
		t.Fatalf("alerts posted = %d, want 0", am.count())
	}
}

func TestOffendersOmittedForUnattributedFamilies(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	// Isolation has no per-peer attribution; the floor sends direct without
	// querying or emitting offenders.
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
		peerVector("desk-one", "admin", "desktop", "5"),
	})
	prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
		endpointVector("desk-one", "admin", "desktop", "198.51.100.11:51820", 1700000000),
	})

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.Band != wardbell.BandSendDirect || !decision.Posted {
		t.Fatalf("decision = %+v, want posted send_direct", decision)
	}
	alert := am.last(t)
	if _, ok := alert.Annotations["offenders"]; ok {
		t.Fatalf("offenders annotation emitted for isolation: %v", alert.Annotations)
	}
}

func TestOffendersExcludeZeroValuePeers(t *testing.T) {
	t.Run("zeros are dropped even when fewer than three positives remain", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "endpoint_changes", "value", "2")
		prom.setSignal(queries, "young_peer", "value", "1")
		prom.setSignal(queries, "rx_spike", "value", "1048576")
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("aaa-zero", "admin", "desktop", "0"),
			peerVector("desk-one", "admin", "desktop", "5"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("aaa-zero-data", "admin", "desktop", "0"),
			peerVector("laptop", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("aaa-zero", "admin", "desktop", "198.51.100.10:51820", 1700000000),
			endpointVector("desk-one", "admin", "desktop", "198.51.100.11:51820", 1700000000),
			endpointVector("aaa-zero-data", "admin", "desktop", "198.51.100.20:51820", 1700000000),
			endpointVector("laptop", "admin", "desktop", "198.51.100.21:51820", 1700000000),
		})

		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !decision.Posted || decision.Band != wardbell.BandGrey {
			t.Fatalf("decision = %+v, want posted grey", decision)
		}
		got := am.last(t).Annotations["offenders"]
		want := "identity: desk-one (admin, desktop, 198.51.100.11:51820); data_movement: laptop (admin, desktop)"
		if got != want {
			t.Fatalf("offenders annotation = %q, want %q", got, want)
		}
		for _, zero := range []string{"aaa-zero", "aaa-zero-data"} {
			if strings.Contains(got, zero) {
				t.Fatalf("zero-value peer %q appeared in %q", zero, got)
			}
		}
	})

	t.Run("a family with only zero values is absent", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "endpoint_changes", "value", "2")
		prom.setSignal(queries, "young_peer", "value", "1")
		prom.setSignal(queries, "rx_spike", "value", "1048576")
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("zero-ident", "admin", "desktop", "0"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("laptop", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("zero-ident", "admin", "desktop", "198.51.100.30:51820", 1700000000),
			endpointVector("laptop", "admin", "desktop", "198.51.100.31:51820", 1700000000),
		})

		if _, err := svc.Tick(context.Background()); err != nil {
			t.Fatalf("Tick: %v", err)
		}
		got := am.last(t).Annotations["offenders"]
		if got != "data_movement: laptop (admin, desktop)" {
			t.Fatalf("offenders annotation = %q, want only data_movement", got)
		}
		if strings.Contains(got, "identity:") || strings.Contains(got, "zero-ident") {
			t.Fatalf("zero-only identity family appeared in %q", got)
		}
	})

	t.Run("all zero values omit the annotation", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		prom.setSignal(queries, "endpoint_changes", "value", "2")
		prom.setSignal(queries, "young_peer", "value", "1")
		prom.setSignal(queries, "rx_spike", "value", "1048576")
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("zero-ident", "admin", "desktop", "0"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("zero-data", "admin", "desktop", "0"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("zero-ident", "admin", "desktop", "198.51.100.40:51820", 1700000000),
			endpointVector("zero-data", "admin", "desktop", "198.51.100.41:51820", 1700000000),
		})

		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if !decision.Posted {
			t.Fatalf("decision = %+v, want posted alert", decision)
		}
		if _, ok := am.last(t).Annotations["offenders"]; ok {
			t.Fatalf("offenders annotation emitted for all-zero peers: %v", am.last(t).Annotations)
		}
	})
}

func TestOffendersOnlyIncludeDecisionFamilies(t *testing.T) {
	t.Run("floor family below one is included while a 0.01 family is excluded", func(t *testing.T) {
		svc, prom, _, queries, _ := newFixtures(t)
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("desk-floor", "admin", "desktop", "5"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("laptop-small", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("desk-floor", "admin", "desktop", "198.51.100.50:51820", 1700000000),
			endpointVector("laptop-small", "admin", "desktop", "198.51.100.51:51820", 1700000000),
		})
		output := wardbell.Output{
			Band:         wardbell.BandGrey,
			FloorApplied: true,
			FloorFamily:  "identity",
			Families: []wardbell.FamilyScore{
				{ID: "identity", X: 0.01, Score: 0.2},
				{ID: "data_movement", X: 0.0012, Score: 0.01},
			},
		}

		got := svc.offenderAnnotation(context.Background(), output)
		want := "identity: desk-floor (admin, desktop, 198.51.100.50:51820)"
		if got != want {
			t.Fatalf("offenders annotation = %q, want only the floor family %q", got, want)
		}
	})

	t.Run("family score at the placeholder threshold is included", func(t *testing.T) {
		svc, prom, _, queries, _ := newFixtures(t)
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("desk-one", "admin", "desktop", "5"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("laptop-small", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("desk-one", "admin", "desktop", "198.51.100.60:51820", 1700000000),
			endpointVector("laptop-small", "admin", "desktop", "198.51.100.61:51820", 1700000000),
		})
		output := wardbell.Output{
			Band: wardbell.BandGrey,
			Families: []wardbell.FamilyScore{
				{ID: "identity", X: 0.05, Score: PlaceholderOffenderMinFamilyScore},
				{ID: "data_movement", X: 0.0012, Score: 0.01},
			},
		}

		got := svc.offenderAnnotation(context.Background(), output)
		want := "identity: desk-one (admin, desktop, 198.51.100.60:51820)"
		if got != want {
			t.Fatalf("offenders annotation = %q, want the family at the threshold %q", got, want)
		}
	})

	t.Run("families below one without a floor emit nothing", func(t *testing.T) {
		svc, prom, _, queries, _ := newFixtures(t)
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("desk-small", "admin", "desktop", "5"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("laptop-small", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("desk-small", "admin", "desktop", "198.51.100.70:51820", 1700000000),
			endpointVector("laptop-small", "admin", "desktop", "198.51.100.71:51820", 1700000000),
		})
		output := wardbell.Output{
			Band: wardbell.BandGrey,
			Families: []wardbell.FamilyScore{
				{ID: "identity", X: 0.05, Score: 0.5},
				{ID: "data_movement", X: 0.0012, Score: 0.01},
			},
		}

		if got := svc.offenderAnnotation(context.Background(), output); got != "" {
			t.Fatalf("offenders annotation = %q, want none for families below 1.0", got)
		}
	})

	t.Run("a grey identity alert does not query data_movement at 0.01", func(t *testing.T) {
		svc, prom, am, queries, _ := newFixtures(t)
		activateAdminDesktopGrey(t, prom, queries)
		// rx_spike at 1260 / 1048576 intensity gives data_movement a score near 0.01.
		prom.setSignal(queries, "rx_spike", "value", "1260")
		prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
			peerVector("desk-floor", "admin", "desktop", "5"),
		})
		prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
			peerVector("laptop-small", "admin", "desktop", "3"),
		})
		prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
			endpointVector("desk-floor", "admin", "desktop", "198.51.100.80:51820", 1700000000),
			endpointVector("laptop-small", "admin", "desktop", "198.51.100.81:51820", 1700000000),
		})

		decision, err := svc.Tick(context.Background())
		if err != nil {
			t.Fatalf("Tick: %v", err)
		}
		if decision.Band != wardbell.BandGrey || !decision.FloorApplied || !decision.Posted {
			t.Fatalf("decision = %+v, want posted grey identity floor", decision)
		}
		var dataScore float64
		foundData := false
		for _, family := range decision.Families {
			if family.Name == "data_movement" {
				dataScore = family.Score
				foundData = true
			}
		}
		if !foundData || dataScore <= 0 || dataScore >= PlaceholderOffenderMinFamilyScore {
			t.Fatalf("data_movement score = %v (found=%v), want a small positive score below %v", dataScore, foundData, PlaceholderOffenderMinFamilyScore)
		}
		got := am.last(t).Annotations["offenders"]
		want := "identity: desk-floor (admin, desktop, 198.51.100.80:51820)"
		if got != want {
			t.Fatalf("offenders annotation = %q, want only identity at data_movement score %v", got, dataScore)
		}
	})
}

func TestOffenderQueriesFollowAppliedFloor(t *testing.T) {
	tests := []struct {
		name                string
		signals             map[string]string
		wantBand            string
		wantFloorFamily     string
		wantLabel           string
		wantOffenders       string
		wantOffenderQueries []string
	}{
		{
			name:                "lateral floor with identity at 6.30 queries no offenders",
			signals:             map[string]string{"lateral_drop_guest_to_all": "10", "endpoint_changes": "1.10365", "rx_spike": "1048576"},
			wantBand:            wardbell.BandGrey,
			wantFloorFamily:     "lateral",
			wantLabel:           "lateral",
			wantOffenders:       "",
			wantOffenderQueries: []string{},
		},
		{
			name:                "identity floor queries only identity offenders",
			signals:             map[string]string{"admin_desktop_new_endpoint": "1", "rx_spike": "1048576"},
			wantBand:            wardbell.BandGrey,
			wantFloorFamily:     "identity",
			wantLabel:           "identity",
			wantOffenders:       "identity: p1 (admin, desktop, 192.0.2.11:51820)",
			wantOffenderQueries: []string{"identity_endpoints", "identity_peers"},
		},
		{
			name:                "no floor queries families at the score threshold",
			signals:             map[string]string{"endpoint_changes": "2", "young_peer": "1", "rx_spike": "1048576"},
			wantBand:            wardbell.BandGrey,
			wantFloorFamily:     "",
			wantLabel:           "identity",
			wantOffenders:       "identity: p1 (admin, desktop, 192.0.2.11:51820); data_movement: p2 (admin, desktop)",
			wantOffenderQueries: []string{"identity_endpoints", "identity_peers", "data_movement_peers"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, prom, am, queries, _ := newFixtures(t)
			for signal, value := range tc.signals {
				prom.setSignal(queries, signal, "value", value)
			}
			prom.setVector(t, queries.Offenders.IdentityPeers, []fakeVectorSample{
				peerVector("p1", "admin", "desktop", "5"),
			})
			prom.setVector(t, queries.Offenders.IdentityEndpoints, []fakeVectorSample{
				endpointVector("p1", "admin", "desktop", "192.0.2.11:51820", 1700000000),
			})
			prom.setVector(t, queries.Offenders.DataMovementPeers, []fakeVectorSample{
				peerVector("p2", "admin", "desktop", "3"),
			})

			decision, err := svc.Tick(context.Background())
			if err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if decision.Band != tc.wantBand || decision.FloorApplied != (tc.wantFloorFamily != "") {
				t.Fatalf("decision = band %q floor %t, want %q %t", decision.Band, decision.FloorApplied, tc.wantBand, tc.wantFloorFamily != "")
			}
			if tc.wantFloorFamily == "lateral" {
				found := false
				for _, family := range decision.Families {
					if family.Name != "identity" {
						continue
					}
					found = true
					if family.Score < 6.2 || family.Score > 6.4 {
						t.Fatalf("identity score = %v, want about 6.30", family.Score)
					}
				}
				if !found {
					t.Fatal("identity family missing from the decision")
				}
			}

			alert := am.last(t)
			if alert.Labels["family"] != tc.wantLabel {
				t.Fatalf("family label = %q, want %q", alert.Labels["family"], tc.wantLabel)
			}
			got, present := alert.Annotations["offenders"]
			if tc.wantOffenders == "" {
				if present {
					t.Fatalf("offenders annotation = %q, want none", got)
				}
			} else if !present || got != tc.wantOffenders {
				t.Fatalf("offenders annotation = %q (present=%t), want %q", got, present, tc.wantOffenders)
			}

			offenderTemplates := map[string]string{
				"identity_endpoints":  queries.Offenders.IdentityEndpoints,
				"identity_peers":      queries.Offenders.IdentityPeers,
				"data_movement_peers": queries.Offenders.DataMovementPeers,
			}
			seen := map[string]bool{}
			for _, query := range prom.recordedQueries() {
				for name, template := range offenderTemplates {
					if query == wardbell.RenderQuery(template, "15m") {
						seen[name] = true
					}
				}
			}
			if len(seen) != len(tc.wantOffenderQueries) {
				t.Fatalf("offender queries = %v, want exactly %v", seen, tc.wantOffenderQueries)
			}
			for _, name := range tc.wantOffenderQueries {
				if !seen[name] {
					t.Fatalf("offender queries = %v, missing %q", seen, name)
				}
			}
		})
	}
}
