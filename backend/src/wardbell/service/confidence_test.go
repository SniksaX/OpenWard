package service

import (
	"context"
	"math"
	"testing"

	"openward/src/wardbell"
)

func TestServeConfidenceDurationResetsAfterZeroTick(t *testing.T) {
	svc, prom, _, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")

	first, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("first Tick: %v", err)
	}
	if first.DurationSeconds != 60 || first.Samples != 1 {
		t.Fatalf("first decision duration=%d samples=%d, want 60 and 1", first.DurationSeconds, first.Samples)
	}
	if first.Confidence >= 1 {
		t.Fatalf("first confidence = %v, want below 1", first.Confidence)
	}

	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "0")
	zero, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("zero Tick: %v", err)
	}
	if zero.DurationSeconds != 0 {
		t.Fatalf("zero tick duration = %d, want 0", zero.DurationSeconds)
	}

	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	after, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("after-zero Tick: %v", err)
	}
	if after.DurationSeconds != 60 {
		t.Fatalf("duration after zero tick = %d, want 60 (run reset)", after.DurationSeconds)
	}
	if after.Samples != 3 {
		t.Fatalf("samples after zero tick = %d, want 3 actual data ticks", after.Samples)
	}
}

func TestTickAlertAnnotationsUseRealValuesAndInvolvedPeers(t *testing.T) {
	svc, prom, am, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	prom.setFamily(queries, "availability", "peers", "4")
	prom.setFamily(queries, "host_stress", "peers", "4")
	prom.setFamily(queries, "lateral", "peers", "4")

	decision, err := svc.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if decision.DurationSeconds != 60 || decision.Samples != 1 {
		t.Fatalf("decision duration=%d samples=%d, want 60 and 1", decision.DurationSeconds, decision.Samples)
	}
	alert := am.last(t)
	if alert.Annotations["peers"] != "p1" {
		t.Fatalf("peers annotation = %q, want only the involved p1", alert.Annotations["peers"])
	}
	if alert.Annotations["duration_seconds"] != "60" {
		t.Fatalf("duration_seconds annotation = %q, want 60", alert.Annotations["duration_seconds"])
	}
	if alert.Annotations["samples"] != "1" {
		t.Fatalf("samples annotation = %q, want 1", alert.Annotations["samples"])
	}
	if _, present := alert.Annotations["confidence_partial"]; present {
		t.Fatalf("serve alert has confidence_partial: %v", alert.Annotations)
	}
}

func TestNormalAlertAddsConfidencePartialWhenTrue(t *testing.T) {
	window := wardbell.Window{
		Minutes:         5,
		Signals:         []wardbell.Signal{{ID: "mirror_drop_server_to_admin", Value: 2.1715, BaselineWindows: 99}},
		PeersInvolved:   map[string]int{"isolation_breach": 1},
		DurationSeconds: 60,
		Samples:         1,
	}
	output, err := wardbell.Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	labels, annotations := normalAlert(window, output)
	if labels["alertname"] != "Wardbell" {
		t.Fatalf("labels = %v", labels)
	}
	if _, present := annotations["confidence_partial"]; present {
		t.Fatalf("confidence_partial present when false: %v", annotations)
	}
	output.ConfidencePartial = true
	_, annotations = normalAlert(window, output)
	if annotations["confidence_partial"] != "true" {
		t.Fatalf("confidence_partial = %q, want true", annotations["confidence_partial"])
	}
}

func TestOnceWithoutHistorySetsConfidencePartial(t *testing.T) {
	svc, prom, _, queries, _ := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if !decision.ConfidencePartial {
		t.Fatal("once without history must set confidence_partial")
	}
	if decision.DurationSeconds != 900 || decision.Samples != 15 {
		t.Fatalf("fallback duration=%d samples=%d, want window 900 and family query samples 15", decision.DurationSeconds, decision.Samples)
	}
	if decision.Confidence >= 1 {
		t.Fatalf("fallback confidence = %v, want below 1", decision.Confidence)
	}
}

func TestOnceWithHistoryComputesRunAndSamples(t *testing.T) {
	svc, prom, _, queries, clock := newFixtures(t)
	prom.setSignal(queries, "mirror_drop_server_to_admin", "value", "5")
	now := clock.Now().Unix()
	points := []rangePoint{
		{Timestamp: now - 120, Value: 0},
		{Timestamp: now - 60, Value: 5},
		{Timestamp: now, Value: 5},
	}
	prom.setRange(queries, "mirror_drop_server_to_admin", points)
	prom.setRange(queries, "mirror_drop_server_to_humans", points)

	decision, err := svc.Once(context.Background())
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if decision.ConfidencePartial {
		t.Fatal("once with complete range history must not set confidence_partial")
	}
	if decision.DurationSeconds != 120 || decision.Samples != 3 {
		t.Fatalf("history duration=%d samples=%d, want 120 and 3", decision.DurationSeconds, decision.Samples)
	}
	// isolation_breach drops the peers term: duration 120/300, samples 3/12,
	// families 1/3, renormalized over weights 0.8.
	want := (0.3*(120.0/300.0) + 0.2*(3.0/12.0) + 0.3*(1.0/3.0)) / 0.8
	if math.Abs(decision.Confidence-want) > 1e-9 {
		t.Fatalf("confidence = %v, want %v", decision.Confidence, want)
	}
}

func TestAlertDurationAndSamplesUseDecisiveFamily(t *testing.T) {
	tests := []struct {
		name         string
		runs         map[string]int
		signals      map[string]string
		wantBand     string
		wantFloor    bool
		wantTop      string
		wantLabel    string
		wantDuration string
		wantSamples  string
	}{
		{
			name:         "lateral floor ignores the longer host_stress run",
			runs:         map[string]int{"lateral": 3, "host_stress": 999},
			signals:      map[string]string{"lateral_drop_guest_to_all": "10", "load_high": "4"},
			wantBand:     wardbell.BandGrey,
			wantFloor:    true,
			wantTop:      "lateral",
			wantLabel:    "lateral",
			wantDuration: "240",
			wantSamples:  "1",
		},
		{
			name:         "no floor uses the identity top family run",
			runs:         map[string]int{"identity": 3, "host_stress": 999},
			signals:      map[string]string{"endpoint_changes": "2", "young_peer": "1", "rx_spike": "1048576", "load_high": "4"},
			wantBand:     wardbell.BandGrey,
			wantFloor:    false,
			wantTop:      "identity",
			wantLabel:    "identity",
			wantDuration: "240",
			wantSamples:  "1",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc, prom, am, queries, _ := newFixtures(t)
			for family, run := range tc.runs {
				svc.familyRuns[family] = run
			}
			for signal, value := range tc.signals {
				prom.setSignal(queries, signal, "value", value)
			}
			decision, err := svc.Tick(context.Background())
			if err != nil {
				t.Fatalf("Tick: %v", err)
			}
			if decision.Band != tc.wantBand || decision.FloorApplied != tc.wantFloor || decision.TopFamily != tc.wantTop {
				t.Fatalf("decision = band %q score %v floor %t floor_family %q top %q families %+v, want %q %t %q", decision.Band, decision.Score, decision.FloorApplied, decision.FloorFamily, decision.TopFamily, decision.Families, tc.wantBand, tc.wantFloor, tc.wantTop)
			}
			if decision.DurationSeconds != 240 || decision.Samples != 1 {
				t.Fatalf("decision duration=%d samples=%d, want 240 and 1", decision.DurationSeconds, decision.Samples)
			}
			alert := am.last(t)
			if alert.Annotations["duration_seconds"] != tc.wantDuration {
				t.Fatalf("duration_seconds = %q, want %q", alert.Annotations["duration_seconds"], tc.wantDuration)
			}
			if alert.Annotations["samples"] != tc.wantSamples {
				t.Fatalf("samples = %q, want %q", alert.Annotations["samples"], tc.wantSamples)
			}
			if alert.Labels["family"] != tc.wantLabel {
				t.Fatalf("family label = %q, want %q", alert.Labels["family"], tc.wantLabel)
			}
		})
	}
}

func TestApplyContributingWindowStatsFallback(t *testing.T) {
	tests := []struct {
		name         string
		output       wardbell.Output
		window       wardbell.Window
		wantDuration int
		wantSamples  int
	}{
		{
			name: "lateral floor uses only the lateral maps",
			output: wardbell.Output{
				FloorApplied: true,
				FloorFamily:  "lateral",
				Families: []wardbell.FamilyScore{
					{ID: "identity", X: 1, Score: 9.09},
					{ID: "lateral", X: 1, Score: 9.09},
					{ID: "host_stress", X: 1, Score: 2.27},
				},
			},
			window: wardbell.Window{
				DurationSeconds:       900,
				Samples:               15,
				FamilyDurationSeconds: map[string]int{"identity": 120, "lateral": 240, "host_stress": 60000},
				FamilySamples:         map[string]int{"identity": 2, "lateral": 4, "host_stress": 16},
			},
			wantDuration: 240,
			wantSamples:  4,
		},
		{
			name: "no floor uses the top identity family maps",
			output: wardbell.Output{
				Families: []wardbell.FamilyScore{
					{ID: "identity", X: 1, Score: 12.50},
					{ID: "host_stress", X: 1, Score: 2.27},
				},
			},
			window: wardbell.Window{
				DurationSeconds:       900,
				Samples:               15,
				FamilyDurationSeconds: map[string]int{"identity": 180, "host_stress": 60000},
				FamilySamples:         map[string]int{"identity": 3, "host_stress": 16},
			},
			wantDuration: 180,
			wantSamples:  3,
		},
		{
			name: "missing decisive map entries fall back to the window",
			output: wardbell.Output{
				FloorApplied: true,
				FloorFamily:  "lateral",
				Families: []wardbell.FamilyScore{
					{ID: "lateral", X: 1, Score: 9.09},
					{ID: "host_stress", X: 1, Score: 2.27},
				},
			},
			window: wardbell.Window{
				DurationSeconds:       900,
				Samples:               15,
				FamilyDurationSeconds: map[string]int{"host_stress": 60000},
				FamilySamples:         map[string]int{"host_stress": 16},
			},
			wantDuration: 900,
			wantSamples:  15,
		},
		{
			name: "decisive family with x zero keeps zero",
			output: wardbell.Output{
				Families: []wardbell.FamilyScore{
					{ID: "identity", X: 0, Score: 0},
					{ID: "host_stress", X: 0, Score: 0},
				},
			},
			window: wardbell.Window{
				DurationSeconds:       900,
				Samples:               15,
				FamilyDurationSeconds: map[string]int{"identity": 240, "host_stress": 60000},
				FamilySamples:         map[string]int{"identity": 4, "host_stress": 16},
			},
			wantDuration: 0,
			wantSamples:  0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			applyContributingWindowStats(&tc.window, tc.output)
			if tc.window.DurationSeconds != tc.wantDuration || tc.window.Samples != tc.wantSamples {
				t.Fatalf("duration=%d samples=%d, want %d and %d", tc.window.DurationSeconds, tc.window.Samples, tc.wantDuration, tc.wantSamples)
			}
		})
	}
}
