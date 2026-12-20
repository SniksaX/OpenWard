package wardbell

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// WARD_BELL_UPDATE=1 rewrites the committed synthetic traces from this helper.
const syntheticSeed = int64(20261214)

func syntheticSignal(id string, base, factor float64) Signal {
	return Signal{ID: id, Value: base * factor, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
}

// generateSyntheticTraces is the deterministic test helper generator. Every
// record is marked synthetic and labeled by construction from the scenario.
func generateSyntheticTraces(seed int64) []Trace {
	rng := rand.New(rand.NewSource(seed))
	factor := func() float64 { return 0.9 + 0.2*rng.Float64() }
	duration := func() int { return 240 + rng.Intn(121) }
	samples := func() int { return 8 + rng.Intn(9) }
	hour := func() int { return rng.Intn(24) }
	weekday := func() int { return rng.Intn(7) }
	baseWindow := func(signals []Signal, peers map[string]int, durationSeconds, sampleCount int, context Context) Window {
		return Window{
			Minutes:         5,
			Signals:         signals,
			PeersInvolved:   peers,
			DurationSeconds: durationSeconds,
			Samples:         sampleCount,
			Context:         context,
		}
	}

	traces := make([]Trace, 0, len(scenarioOrder))
	add := func(scenario string, window Window) {
		traces = append(traces, Trace{
			Synthetic: true,
			Scenario:  scenario,
			Label:     scenarioLabels[scenario],
			Window:    window,
		})
	}

	f := factor()
	add("server_pings_user", baseWindow(
		[]Signal{
			syntheticSignal("mirror_drop_server_to_admin", 5, f),
			syntheticSignal("mirror_drop_server_to_humans", 2.5, f),
		},
		map[string]int{"isolation_breach": 1 + rng.Intn(2)},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
	))

	f = factor()
	if rng.Intn(2) == 0 {
		add("port_scan_guest_or_employee", baseWindow(
			[]Signal{syntheticSignal("lateral_drop_guest_to_all", 20, f)},
			map[string]int{"lateral": 1},
			duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
		))
	} else {
		add("port_scan_guest_or_employee", baseWindow(
			[]Signal{
				syntheticSignal("lateral_drop_employee_to_servers", 20, f),
				syntheticSignal("lateral_drop_employee_to_humans", 10, f),
			},
			map[string]int{"lateral": 1},
			duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
		))
	}

	f = factor()
	add("stolen_key_new_endpoint", baseWindow(
		[]Signal{
			syntheticSignal("endpoint_changes", 4, f),
			syntheticSignal("new_endpoint", 1, f),
			syntheticSignal("rx_spike", 1500000, f),
			syntheticSignal("tx_spike", 500000, f),
		},
		map[string]int{"identity": 1, "data_movement": 1},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
	))

	f = factor()
	add("tunnel_or_service_down", baseWindow(
		[]Signal{
			syntheticSignal("service_down", 1, f),
			syntheticSignal("always_on_silent", 1, f),
		},
		map[string]int{"availability": 1},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
	))

	f = factor()
	add("large_legitimate_download", baseWindow(
		[]Signal{
			syntheticSignal("rx_spike", 1500000, f),
			syntheticSignal("tx_spike", 500000, f),
		},
		map[string]int{"data_movement": 1 + rng.Intn(2)},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday()},
	))

	f = factor()
	add("laptop_sleep", baseWindow(
		[]Signal{
			syntheticSignal("endpoint_changes", 2, f),
			syntheticSignal("always_on_silent", 1, f),
		},
		map[string]int{"identity": 1, "availability": 1},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday(), SleepingLaptopPeersInvolved: map[string]int{"identity": 1, "availability": 1}},
	))

	f = factor()
	blipDuration := 30 + rng.Intn(30)
	blipSamples := 1 + rng.Intn(2)
	add("self_healing_blip", baseWindow(
		[]Signal{
			syntheticSignal("load_high", 6, f),
			syntheticSignal("disk_used_high", 0.2, f),
		},
		map[string]int{"host_stress": 1},
		blipDuration, blipSamples, Context{HourLocal: hour(), Weekday: weekday()},
	))

	f = factor()
	add("planned_maintenance", baseWindow(
		[]Signal{
			syntheticSignal("service_down", 1, f),
			syntheticSignal("endpoint_changes", 2, f),
			syntheticSignal("lateral_drop_guest_to_all", 20, f),
			syntheticSignal("rx_spike", 1500000, f),
		},
		map[string]int{"availability": 1, "identity": 1, "lateral": 1, "data_movement": 1},
		duration(), samples(), Context{HourLocal: hour(), Weekday: weekday(), MaintenanceWindow: true},
	))

	return traces
}

func loadCommittedGolden(t *testing.T) Golden {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "synthetic-replay.golden.json"))
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	golden, err := ParseGolden(data)
	if err != nil {
		t.Fatalf("ParseGolden: %v", err)
	}
	return golden
}

func TestGenerateSyntheticTraces(t *testing.T) {
	traces := generateSyntheticTraces(syntheticSeed)
	if len(traces) != len(scenarioOrder) {
		t.Fatalf("traces = %d, want %d", len(traces), len(scenarioOrder))
	}
	for i, scenario := range scenarioOrder {
		trace := traces[i]
		if trace.Scenario != scenario {
			t.Fatalf("trace %d scenario = %q, want %q", i, trace.Scenario, scenario)
		}
		if !trace.Synthetic {
			t.Fatalf("trace %d is not marked synthetic", i)
		}
		if err := trace.Validate(); err != nil {
			t.Fatalf("trace %d invalid: %v", i, err)
		}
	}
	again := generateSyntheticTraces(syntheticSeed)
	if !reflect.DeepEqual(traces, again) {
		t.Fatal("generator is not deterministic for the same seed")
	}

	golden, err := BuildGolden(traces)
	if err != nil {
		t.Fatalf("BuildGolden: %v", err)
	}
	// Known gaps are declared in the golden file; the replay command and this
	// test use the same declarations.
	golden.KnownGaps = loadCommittedGolden(t).KnownGaps
	if failures := GateFailures(golden); len(failures) > 0 {
		t.Fatalf("gate failures: %v", failures)
	}
	wantBands := map[string]string{
		"server_pings_user":           BandSendDirect,
		"port_scan_guest_or_employee": BandGrey,
		"stolen_key_new_endpoint":     BandIgnore,
		"tunnel_or_service_down":      BandSendDirect,
		"large_legitimate_download":   BandIgnore,
		"laptop_sleep":                BandIgnore,
		"self_healing_blip":           BandIgnore,
		"planned_maintenance":         BandIgnore,
	}
	for _, trace := range golden.Traces {
		if trace.Band != wantBands[trace.Scenario] {
			t.Fatalf("scenario %q band = %q, want %q", trace.Scenario, trace.Band, wantBands[trace.Scenario])
		}
		if trace.Label == LabelBenign && trace.Band == BandSendDirect {
			t.Fatalf("benign scenario %q reached send_direct", trace.Scenario)
		}
	}

	encoded, err := EncodeTraces(traces)
	if err != nil {
		t.Fatalf("EncodeTraces: %v", err)
	}
	if os.Getenv("WARD_BELL_UPDATE") == "1" {
		if err := os.WriteFile(filepath.Join("testdata", "synthetic-traces.jsonl"), encoded, 0o644); err != nil {
			t.Fatalf("write synthetic traces: %v", err)
		}
	}
	committed, err := os.ReadFile(filepath.Join("testdata", "synthetic-traces.jsonl"))
	if err != nil {
		t.Fatalf("read committed synthetic traces (run with WARD_BELL_UPDATE=1 to generate): %v", err)
	}
	if !bytes.Equal(committed, encoded) {
		t.Fatal("committed synthetic traces differ from the deterministic generator")
	}
}

func TestReplayGolden(t *testing.T) {
	traces := generateSyntheticTraces(syntheticSeed)
	actual, err := BuildGolden(traces)
	if err != nil {
		t.Fatalf("BuildGolden: %v", err)
	}
	data, err := os.ReadFile(filepath.Join("testdata", "synthetic-replay.golden.json"))
	if err != nil {
		t.Fatalf("read golden (run the replay command with -update): %v", err)
	}
	expected, err := ParseGolden(data)
	if err != nil {
		t.Fatalf("ParseGolden: %v", err)
	}
	if diffs := CompareGolden(expected, actual); len(diffs) > 0 {
		t.Fatalf("golden differences: %v", diffs)
	}
	actual.KnownGaps = expected.KnownGaps
	if failures := GateFailures(actual); len(failures) > 0 {
		t.Fatalf("gate failures: %v", failures)
	}
}

func TestReplayDetectsBandChange(t *testing.T) {
	traces := generateSyntheticTraces(syntheticSeed)
	actual, err := BuildGolden(traces)
	if err != nil {
		t.Fatalf("BuildGolden: %v", err)
	}
	changed := actual
	changed.Traces = append([]GoldenTrace(nil), actual.Traces...)
	changed.Traces[0].Band = BandIgnore
	diffs := CompareGolden(changed, actual)
	if len(diffs) == 0 {
		t.Fatal("band change was not detected")
	}
	foundBand := false
	for _, diff := range diffs {
		if strings.Contains(diff, "band changed") {
			foundBand = true
		}
	}
	if !foundBand {
		t.Fatalf("diff does not mention the band change: %v", diffs)
	}

	gated := actual
	gated.Traces = append([]GoldenTrace(nil), actual.Traces...)
	gated.Traces[0].Band = BandIgnore
	if failures := GateFailures(gated); len(failures) == 0 {
		t.Fatal("gate did not fail for a real scenario in the ignore band")
	}
}

func TestTraceValidation(t *testing.T) {
	valid := generateSyntheticTraces(syntheticSeed)[0]
	tests := []struct {
		name string
		line string
	}{
		{name: "not synthetic", line: `{"synthetic":false,"scenario":"server_pings_user","label":"real","window":{}}`},
		{name: "unknown scenario", line: `{"synthetic":true,"scenario":"unknown","label":"real","window":{}}`},
		{name: "wrong label", line: `{"synthetic":true,"scenario":"server_pings_user","label":"benign","window":{}}`},
		{name: "unknown field", line: `{"synthetic":true,"scenario":"server_pings_user","label":"real","window":{},"extra":1}`},
		{name: "trailing data", line: `{"synthetic":true,"scenario":"server_pings_user","label":"real","window":{}} {}`},
		{name: "empty", line: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseTraceLine([]byte(tc.line)); err == nil {
				t.Fatal("ParseTraceLine() error = nil, want error")
			}
		})
	}
	encoded, err := EncodeTraces([]Trace{valid})
	if err != nil {
		t.Fatalf("EncodeTraces: %v", err)
	}
	decoded, err := ReadTraces(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("ReadTraces: %v", err)
	}
	if len(decoded) != 1 || !reflect.DeepEqual(decoded[0], valid) {
		t.Fatalf("round trip failed: %+v", decoded)
	}
	if _, err := ReadTraces(bytes.NewReader(nil)); err == nil {
		t.Fatal("empty trace stream must be rejected")
	}
}

func TestDeclaredKnownGaps(t *testing.T) {
	golden := loadCommittedGolden(t)
	if err := golden.ValidateKnownGaps(); err != nil {
		t.Fatalf("ValidateKnownGaps: %v", err)
	}
	want := map[string]string{
		"stolen_key_new_endpoint": "grey",
	}
	if len(golden.KnownGaps) != len(want) {
		t.Fatalf("known gaps = %+v, want exactly %v", golden.KnownGaps, want)
	}
	for _, gap := range golden.KnownGaps {
		if got, ok := want[gap.Scenario]; !ok || got != gap.ExpectedBand || gap.Reason == "" {
			t.Fatalf("unexpected known gap %+v", gap)
		}
	}
}

func TestKnownGapMechanism(t *testing.T) {
	build := func() Golden {
		t.Helper()
		golden, err := BuildGolden(generateSyntheticTraces(syntheticSeed))
		if err != nil {
			t.Fatalf("BuildGolden: %v", err)
		}
		golden.KnownGaps = []KnownGap{
			{Scenario: "stolen_key_new_endpoint", ExpectedBand: BandGrey, Reason: "endpoint plus moderate volume is unvalidated"},
		}
		return golden
	}

	t.Run("missing expected band is a known gap not a failure", func(t *testing.T) {
		golden := build()
		if failures := GateFailures(golden); len(failures) != 0 {
			t.Fatalf("gate failures = %v, want none for declared known gaps", failures)
		}
		reports := KnownGapReports(golden)
		if len(reports) != 1 {
			t.Fatalf("KNOWN GAP reports = %v, want 1", reports)
		}
		for _, report := range reports {
			if !strings.HasPrefix(report, "KNOWN GAP:") || !strings.Contains(report, "stolen_key_new_endpoint") {
				t.Fatalf("report = %q, want KNOWN GAP prefix for stolen_key_new_endpoint", report)
			}
		}
		if list := KnownGapList(golden); len(list) != 1 {
			t.Fatalf("known gap list = %v, want 1 line", list)
		}
	})

	t.Run("meeting expected band fails and asks for removal", func(t *testing.T) {
		golden := build()
		golden.KnownGaps = append(golden.KnownGaps, KnownGap{
			Scenario:     "port_scan_guest_or_employee",
			ExpectedBand: BandGrey,
			Reason:       "lone lateral rule drop is now handled by the lateral grey floor",
		})
		failures := GateFailures(golden)
		if len(failures) != 1 || !strings.Contains(failures[0], "port_scan_guest_or_employee") || !strings.Contains(failures[0], "remove from known_gaps") {
			t.Fatalf("gate failures = %v, want one remove-from-known_gaps failure for port_scan_guest_or_employee", failures)
		}
		reports := KnownGapReports(golden)
		if len(reports) != 1 || !strings.Contains(reports[0], "stolen_key_new_endpoint") {
			t.Fatalf("KNOWN GAP reports = %v, want only the still-missing stolen key", reports)
		}
	})

	t.Run("real scenario outside known gaps still fails", func(t *testing.T) {
		golden := build()
		for i := range golden.Traces {
			if golden.Traces[i].Scenario == "tunnel_or_service_down" {
				golden.Traces[i].Band = BandIgnore
			}
		}
		failures := GateFailures(golden)
		if len(failures) != 1 || !strings.Contains(failures[0], "tunnel_or_service_down") {
			t.Fatalf("gate failures = %v, want non-known real scenario failure", failures)
		}
	})

	t.Run("known gap validation is strict", func(t *testing.T) {
		cases := []struct {
			name string
			gaps []KnownGap
		}{
			{name: "unknown scenario", gaps: []KnownGap{{Scenario: "bogus", ExpectedBand: BandGrey, Reason: "x"}}},
			{name: "duplicate", gaps: []KnownGap{{Scenario: "port_scan_guest_or_employee", ExpectedBand: BandGrey, Reason: "x"}, {Scenario: "port_scan_guest_or_employee", ExpectedBand: BandGrey, Reason: "y"}}},
			{name: "ignore expected band", gaps: []KnownGap{{Scenario: "port_scan_guest_or_employee", ExpectedBand: BandIgnore, Reason: "x"}}},
			{name: "empty reason", gaps: []KnownGap{{Scenario: "port_scan_guest_or_employee", ExpectedBand: BandGrey, Reason: " "}}},
			{name: "multiline reason", gaps: []KnownGap{{Scenario: "port_scan_guest_or_employee", ExpectedBand: BandGrey, Reason: "one\ntwo"}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				golden := build()
				golden.KnownGaps = tc.gaps
				if err := golden.ValidateKnownGaps(); err == nil {
					t.Fatal("ValidateKnownGaps() error = nil, want error")
				}
			})
		}
	})
}
