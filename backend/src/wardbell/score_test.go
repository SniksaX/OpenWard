package wardbell

import (
	"encoding/json"
	"math"
	"math/rand"
	"testing"
)

// Golden hand-computed numbers (placeholders, not measurements):
//
// With N = 99 and n = 0, idf = ln(100) = 4.60517 and ln(1+N) = ln(100), so
// idf_norm = 1.0 for every signal below. Group max means a signal contributes
// at most its weight * 1/(1+k) before other groups are added.
// lateral: value 6.2972, scale 10 -> intensity 0.62972 -> x 0.62972
//   sat = 0.62972/(0.62972+1.2) = 0.34414; 20 * sat = 6.883 -> 6.9 (ignore)
// identity: endpoint_changes value 1.4766, scale 2 -> intensity 0.7383 -> x 0.7383
//   sat = 0.7383/(0.7383+1.2) = 0.38089; 20 * sat = 7.618 -> 7.6 (ignore)
// lateral + identity: 6.883 + 7.618 = 14.501 -> 14.5 (ignore)
// data_movement: rx 1500000 (intensity 1) + tx 500000 (intensity 0.47684) are
//   separate groups -> x 1.47684; sat = 1.47684/(1.47684+1.2) = 0.55170;
//   10 * sat = 5.517 -> 5.5
// lateral + identity + data_movement: 20.018 -> 20.0 (grey)
// isolation: value 2.1715, scale 5 -> intensity 0.4343 -> x 0.4343;
//   sat = 0.4343/(0.4343+1.2) = 0.26576; 35 * sat = 9.302 -> 9.3
//   all four: 29.320 -> 29.3 (send_direct, isolation floor applied)

func obs(id string, value float64) Signal {
	return Signal{ID: id, Value: value, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
}

func goldenWindow(signals ...Signal) Window {
	families := make(map[string]int)
	for _, signal := range signals {
		switch signal.ID {
		case "lateral_drop_guest_to_all", "lateral_drop_gamer_to_internal", "lateral_drop_gamer_to_guest", "lateral_drop_employee_to_servers", "lateral_drop_employee_to_humans":
			families["lateral"] = 1
		case "endpoint_changes", "new_endpoint", "admin_desktop_new_endpoint", "young_peer":
			families["identity"] = 1
		case "mirror_drop_server_to_admin", "mirror_drop_server_to_humans":
			families["isolation_breach"] = 1
		case "service_down", "always_on_silent", "wireguard_scrape_failure", "firewall_scrape_failure", "config_sync_failure", "peer_db_kernel_mismatch":
			families["availability"] = 1
		default:
			families["host_stress"] = 1
		}
	}
	return Window{
		Minutes:         5,
		Signals:         signals,
		PeersInvolved:   families,
		DurationSeconds: 300,
		Samples:         12,
	}
}

func assertNear(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.1 {
		t.Fatalf("%s = %v, want %v within 0.1", name, got, want)
	}
}

func TestGoldenScores(t *testing.T) {
	lateral := obs("lateral_drop_guest_to_all", 6.2972)
	identity := obs("endpoint_changes", 1.4766)
	data := []Signal{obs("rx_spike", 1500000), obs("tx_spike", 500000)}
	isolation := obs("mirror_drop_server_to_admin", 2.1715)

	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}

	tests := []struct {
		name         string
		signals      []Signal
		wantScore    float64
		wantBand     string
		wantFloor    bool
		familyChecks map[string]float64
	}{
		{
			name:      "lateral alone floors to grey",
			signals:   []Signal{lateral},
			wantScore: 6.9,
			wantBand:  BandGrey,
			wantFloor: true,
			familyChecks: map[string]float64{
				"lateral": 6.9,
			},
		},
		{
			name:      "identity alone",
			signals:   []Signal{identity},
			wantScore: 7.6,
			wantBand:  BandIgnore,
			familyChecks: map[string]float64{
				"identity": 7.6,
			},
		},
		{
			name:      "lateral and identity floor to grey",
			signals:   []Signal{lateral, identity},
			wantScore: 14.5,
			wantBand:  BandGrey,
			wantFloor: true,
			familyChecks: map[string]float64{
				"lateral":  6.9,
				"identity": 7.6,
			},
		},
		{
			name:      "identity data and lateral reach grey with lateral floor",
			signals:   append([]Signal{lateral, identity}, data...),
			wantScore: 20.0,
			wantBand:  BandGrey,
			wantFloor: true,
			familyChecks: map[string]float64{
				"lateral":       6.9,
				"identity":      7.6,
				"data_movement": 5.5,
			},
		},
		{
			name:      "isolation pushes the total to send direct",
			signals:   append([]Signal{lateral, identity, isolation}, data...),
			wantScore: 29.3,
			wantBand:  BandSendDirect,
			wantFloor: true,
			familyChecks: map[string]float64{
				"lateral":          6.9,
				"identity":         7.6,
				"data_movement":    5.5,
				"isolation_breach": 9.3,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			output, err := cfg.Score(goldenWindow(tc.signals...))
			if err != nil {
				t.Fatalf("Score: %v", err)
			}
			assertNear(t, "score", output.Score, tc.wantScore)
			if output.Band != tc.wantBand {
				t.Fatalf("band = %q, want %q", output.Band, tc.wantBand)
			}
			if output.FloorApplied != tc.wantFloor {
				t.Fatalf("floor_applied = %v, want %v", output.FloorApplied, tc.wantFloor)
			}
			for family, want := range tc.familyChecks {
				found := false
				for _, scored := range output.Families {
					if scored.ID == family {
						assertNear(t, "family "+family, scored.Score, want)
						found = true
					}
				}
				if !found {
					t.Fatalf("family %q missing from output", family)
				}
			}
		})
	}
}

func TestEmptyInput(t *testing.T) {
	output, err := Score(Window{})
	if err != nil {
		t.Fatalf("Score(empty): %v", err)
	}
	if output.Score != 0 || output.Confidence != 0 || output.FloorApplied {
		t.Fatalf("empty output = %+v, want zero score, zero confidence, no floor", output)
	}
	if output.Band != BandIgnore {
		t.Fatalf("empty band = %q, want ignore", output.Band)
	}
	if len(output.Families) != 6 {
		t.Fatalf("empty families = %d, want 6", len(output.Families))
	}
	for _, family := range output.Families {
		if family.X != 0 || family.Score != 0 || len(family.Signals) != 0 {
			t.Fatalf("empty family %q = %+v, want all zero", family.ID, family)
		}
	}
	if len(output.Filters) != 0 {
		t.Fatalf("empty filters = %v, want none", output.Filters)
	}
}

func TestInvalidWindowRejected(t *testing.T) {
	base := func() Window {
		return Window{
			Minutes:         5,
			Signals:         []Signal{obs("rx_spike", 1)},
			PeersInvolved:   map[string]int{"data_movement": 1},
			DurationSeconds: 300,
			Samples:         12,
		}
	}
	tests := []struct {
		name   string
		mutate func(*Window)
	}{
		{name: "NaN value", mutate: func(w *Window) { w.Signals[0].Value = math.NaN() }},
		{name: "negative value", mutate: func(w *Window) { w.Signals[0].Value = -1 }},
		{name: "positive infinity", mutate: func(w *Window) { w.Signals[0].Value = math.Inf(1) }},
		{name: "NaN baseline", mutate: func(w *Window) { w.Signals[0].BaselineMedian = math.NaN() }},
		{name: "positive infinity baseline", mutate: func(w *Window) { w.Signals[0].BaselineMedian = math.Inf(1) }},
		{name: "negative baseline", mutate: func(w *Window) { w.Signals[0].BaselineMedian = -1 }},
		{name: "negative fires in baseline", mutate: func(w *Window) { w.Signals[0].FiresInBaseline = -1 }},
		{name: "fires above windows", mutate: func(w *Window) { w.Signals[0].BaselineWindows = 1; w.Signals[0].FiresInBaseline = 2 }},
		{name: "unknown signal", mutate: func(w *Window) { w.Signals[0].ID = "unknown_signal" }},
		{name: "negative minutes", mutate: func(w *Window) { w.Minutes = -1 }},
		{name: "negative duration", mutate: func(w *Window) { w.DurationSeconds = -1 }},
		{name: "negative samples", mutate: func(w *Window) { w.Samples = -1 }},
		{name: "negative peers", mutate: func(w *Window) { w.PeersInvolved["data_movement"] = -1 }},
		{name: "unknown family in peers", mutate: func(w *Window) { w.PeersInvolved["bogus"] = 1 }},
		{name: "negative sleeping laptop peers", mutate: func(w *Window) {
			w.PeersInvolved["identity"] = 1
			w.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": -1}
		}},
		{name: "sleeping laptop peers above involved", mutate: func(w *Window) {
			w.PeersInvolved["identity"] = 1
			w.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": 2}
		}},
		{name: "unknown family in sleeping laptop peers", mutate: func(w *Window) {
			w.Context.SleepingLaptopPeersInvolved = map[string]int{"bogus": 1}
		}},
		{name: "non-excusable family in sleeping laptop peers", mutate: func(w *Window) {
			w.Context.SleepingLaptopPeersInvolved = map[string]int{"lateral": 1}
		}},
		{name: "hour out of range", mutate: func(w *Window) { w.Context.HourLocal = 24 }},
		{name: "weekday out of range", mutate: func(w *Window) { w.Context.Weekday = 7 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			window := base()
			tc.mutate(&window)
			if _, err := Score(window); err == nil {
				t.Fatal("Score() error = nil, want error")
			}
		})
	}
}

func TestFloorWithTinyScore(t *testing.T) {
	window := goldenWindow(obs("mirror_drop_server_to_admin", 0.001))
	window.DurationSeconds = 30
	window.Samples = 1
	window.PeersInvolved = map[string]int{"isolation_breach": 1}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.Score >= 1 {
		t.Fatalf("score = %v, want a tiny score", output.Score)
	}
	if output.Band != BandSendDirect || !output.FloorApplied {
		t.Fatalf("band = %q floor = %v, want send_direct with floor applied", output.Band, output.FloorApplied)
	}
}

func TestSingleBlipHasLowConfidence(t *testing.T) {
	window := goldenWindow(obs("lateral_drop_guest_to_all", 6.2972))
	window.DurationSeconds = 30
	window.Samples = 1
	window.PeersInvolved = map[string]int{"lateral": 1}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.Confidence >= 0.5 {
		t.Fatalf("single blip confidence = %v, want below 0.5", output.Confidence)
	}
	if output.Confidence < 0 || output.Confidence > 1 {
		t.Fatalf("confidence = %v, out of range", output.Confidence)
	}
}

func TestSaturationStaysBelowFamilyWeight(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	// With normalized idf, one observation per signal reaches only x = 5; a
	// large repeat count per signal is needed to approach the family weight.
	const repeats = 100
	signals := make([]Signal, 0, len(cfg.Families["lateral"])*repeats)
	for _, id := range cfg.Families["lateral"] {
		for i := 0; i < repeats; i++ {
			signals = append(signals, obs(id, 1000000))
		}
	}
	output, err := cfg.Score(goldenWindow(signals...))
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	for _, family := range output.Families {
		if family.ID == "lateral" {
			if family.Score >= cfg.Weights["lateral"] {
				t.Fatalf("lateral family score = %v, must stay below weight %v", family.Score, cfg.Weights["lateral"])
			}
			if family.Score <= cfg.Weights["lateral"]*0.9 {
				t.Fatalf("lateral family score = %v, want near saturation", family.Score)
			}
		}
	}
	if output.Score > 100 {
		t.Fatalf("total score = %v, must not exceed the weight sum", output.Score)
	}
}

func TestFilters(t *testing.T) {
	isolation := obs("mirror_drop_server_to_admin", 2.1715)
	lateral := obs("lateral_drop_guest_to_all", 6.2972)
	identity := obs("endpoint_changes", 1.4766)
	availability := obs("service_down", 1)

	t.Run("maintenance filters non-isolation only", func(t *testing.T) {
		window := goldenWindow(isolation, lateral, identity, availability)
		window.Context.MaintenanceWindow = true
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if len(output.Filters) != 1 || output.Filters[0].ID != FilterMaintenanceWindow {
			t.Fatalf("filters = %+v, want one maintenance_window filter", output.Filters)
		}
		filter := output.Filters[0]
		if len(filter.Families) != 3 {
			t.Fatalf("filtered families = %v, want lateral, identity, availability", filter.Families)
		}
		for _, family := range output.Families {
			if family.ID == "isolation_breach" {
				if len(family.Signals) != 1 || family.X <= 0 {
					t.Fatalf("isolation_breach must never be filtered: %+v", family)
				}
			} else if family.X != 0 || len(family.Signals) != 0 {
				t.Fatalf("family %q should be filtered, got %+v", family.ID, family)
			}
		}
	})

	t.Run("maintenance never filters isolation alone", func(t *testing.T) {
		window := goldenWindow(isolation)
		window.Context.MaintenanceWindow = true
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if len(output.Filters) != 0 {
			t.Fatalf("filters = %+v, want none when only isolation is present", output.Filters)
		}
		if !output.FloorApplied || output.Band != BandSendDirect {
			t.Fatalf("isolation must still send direct: band=%q floor=%v", output.Band, output.FloorApplied)
		}
	})

	t.Run("sleeping laptops excuse identity and availability", func(t *testing.T) {
		window := goldenWindow(identity, availability)
		window.PeersInvolved = map[string]int{"identity": 1, "availability": 1}
		window.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": 1, "availability": 1}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if len(output.Filters) != 1 || output.Filters[0].ID != FilterSleepingLaptops {
			t.Fatalf("filters = %+v, want one sleeping_laptops filter", output.Filters)
		}
		if output.Score != 0 || output.Band != BandIgnore {
			t.Fatalf("filtered window score = %v band = %q, want zero and ignore", output.Score, output.Band)
		}
	})

	t.Run("mixed family is not excused", func(t *testing.T) {
		window := goldenWindow(identity, availability)
		window.PeersInvolved = map[string]int{"identity": 1, "availability": 2}
		window.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": 1, "availability": 1}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if len(output.Filters) != 1 || output.Filters[0].ID != FilterSleepingLaptops {
			t.Fatalf("filters = %+v, want sleeping_laptops filter for identity only", output.Filters)
		}
		if len(output.Filters[0].Families) != 1 || output.Filters[0].Families[0] != "identity" {
			t.Fatalf("filtered families = %v, want identity only", output.Filters[0].Families)
		}
		if output.Band != BandSendDirect || !output.FloorApplied {
			t.Fatalf("availability must remain and hit its floor: band=%q floor=%v", output.Band, output.FloorApplied)
		}
	})
}

func TestDeterministicOutput(t *testing.T) {
	window := goldenWindow(
		obs("lateral_drop_employee_to_servers", 6.2972),
		obs("endpoint_changes", 1.4766),
		obs("rx_spike", 1500000),
	)
	window.Context.MaintenanceWindow = false
	window.PeersInvolved = map[string]int{"lateral": 1, "identity": 1, "data_movement": 1}

	first, err := Score(window)
	if err != nil {
		t.Fatalf("first Score: %v", err)
	}
	second, err := Score(window)
	if err != nil {
		t.Fatalf("second Score: %v", err)
	}
	firstJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first: %v", err)
	}
	secondJSON, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal second: %v", err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatalf("output is not byte-identical:\n%s\n%s", firstJSON, secondJSON)
	}
	reversed := window
	reversed.Signals = []Signal{window.Signals[2], window.Signals[1], window.Signals[0]}
	third, err := Score(reversed)
	if err != nil {
		t.Fatalf("third Score: %v", err)
	}
	thirdJSON, err := json.Marshal(third)
	if err != nil {
		t.Fatalf("marshal third: %v", err)
	}
	if string(firstJSON) != string(thirdJSON) {
		t.Fatalf("output depends on input signal order:\n%s\n%s", firstJSON, thirdJSON)
	}
}

func TestAvailabilityFloorIsRestricted(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	scrapeFailure := []Signal{
		obs("wireguard_scrape_failure", 1),
		obs("firewall_scrape_failure", 1),
	}
	window := goldenWindow(scrapeFailure...)
	window.PeersInvolved = map[string]int{"availability": 1}
	output, err := cfg.Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.FloorApplied {
		t.Fatalf("lone scrape failure must not apply the availability floor: %+v", output)
	}
	if output.Band != BandIgnore {
		t.Fatalf("lone scrape failure band = %q, want ignore", output.Band)
	}

	for _, id := range []string{"service_down", "always_on_silent", "config_sync_failure"} {
		t.Run(id, func(t *testing.T) {
			window := goldenWindow(obs(id, 1))
			window.PeersInvolved = map[string]int{"availability": 1}
			output, err := cfg.Score(window)
			if err != nil {
				t.Fatalf("Score: %v", err)
			}
			if !output.FloorApplied || output.Band != BandSendDirect {
				t.Fatalf("signal %q should hit the availability floor: band=%q floor=%v", id, output.Band, output.FloorApplied)
			}
		})
	}
}

func TestRepeatedObservationSaturation(t *testing.T) {
	observation := obs("lateral_drop_guest_to_all", 1000000)
	previous := -1.0
	for _, count := range []int{1, 10, 100} {
		signals := make([]Signal, 0, count)
		for i := 0; i < count; i++ {
			signals = append(signals, observation)
		}
		output, err := Score(goldenWindow(signals...))
		if err != nil {
			t.Fatalf("Score(count=%d): %v", count, err)
		}
		lateral := familyByName(t, output, "lateral")
		if lateral.Score <= previous {
			t.Fatalf("lateral score at %d repeats = %v, want above %v", count, lateral.Score, previous)
		}
		if lateral.Score >= 20 {
			t.Fatalf("lateral score at %d repeats = %v, must stay below weight 20", count, lateral.Score)
		}
		previous = lateral.Score
	}
	if previous <= 20*0.9 {
		t.Fatalf("lateral score at 100 repeats = %v, want near saturation", previous)
	}
}

func TestSleepingLaptopFilterDoesNotExcuseMixedFamily(t *testing.T) {
	window := goldenWindow(obs("endpoint_changes", 1.4766), obs("always_on_silent", 1))
	window.PeersInvolved = map[string]int{"identity": 1, "availability": 2}
	window.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": 1, "availability": 1}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if len(output.Filters) != 1 || output.Filters[0].ID != FilterSleepingLaptops {
		t.Fatalf("filters = %+v, want sleeping_laptops", output.Filters)
	}
	if len(output.Filters[0].Families) != 1 || output.Filters[0].Families[0] != "identity" {
		t.Fatalf("mixed availability family must not be excused: filtered families = %v", output.Filters[0].Families)
	}
	for _, family := range output.Families {
		if family.ID == "availability" && len(family.Signals) == 0 {
			t.Fatal("availability signals were filtered despite a mixed family")
		}
	}
}

func TestSleepingLaptopsElsewhereDoNotExcuseIdentity(t *testing.T) {
	window := goldenWindow(obs("new_endpoint", 1), obs("always_on_silent", 1))
	window.PeersInvolved = map[string]int{"identity": 1, "availability": 3}
	window.Context.SleepingLaptopPeersInvolved = map[string]int{"identity": 0, "availability": 3}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if len(output.Filters) != 1 || output.Filters[0].ID != FilterSleepingLaptops {
		t.Fatalf("filters = %+v, want sleeping_laptops for availability only", output.Filters)
	}
	if len(output.Filters[0].Families) != 1 || output.Filters[0].Families[0] != "availability" {
		t.Fatalf("filtered families = %v, want availability only", output.Filters[0].Families)
	}
	for _, family := range output.Families {
		if family.ID == "identity" {
			if len(family.Signals) != 1 || family.X <= 0 {
				t.Fatalf("identity must be scored when the one involved peer is not a sleeping laptop: %+v", family)
			}
		}
		if family.ID == "availability" && len(family.Signals) != 0 {
			t.Fatalf("availability should be excused when all three involved peers are sleeping laptops: %+v", family)
		}
	}
	if output.Band != BandIgnore {
		t.Fatalf("one identity signal with normalized idf should stay ignore: %+v", output)
	}
}

func TestRepeatedObservationUsesEachObservation(t *testing.T) {
	first := Signal{ID: "lateral_drop_guest_to_all", Value: 6.2972, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	second := Signal{ID: "lateral_drop_guest_to_all", Value: 1, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	wantX := 0.62972 + 0.1

	distinct, err := Score(goldenWindow(first, second))
	if err != nil {
		t.Fatalf("Score distinct: %v", err)
	}
	same, err := Score(goldenWindow(first, first))
	if err != nil {
		t.Fatalf("Score same: %v", err)
	}
	if math.Abs(familyX(t, distinct, "lateral")-wantX) > 1e-9 {
		t.Fatalf("distinct x = %v, want %v", familyX(t, distinct, "lateral"), wantX)
	}
	if math.Abs(distinct.Score-same.Score) < 1e-9 {
		t.Fatalf("different observations must score differently from the same observation twice: %v", distinct.Score)
	}
	lateral := familyByName(t, distinct, "lateral")
	if len(lateral.Signals) != 2 {
		t.Fatalf("lateral signal scores = %d, want 2", len(lateral.Signals))
	}
	if math.Abs(lateral.Signals[0].Intensity-0.1) > 1e-9 || math.Abs(lateral.Signals[1].Intensity-0.62972) > 1e-9 {
		t.Fatalf("signal order/intensity = %+v, want deterministic ascending value order", lateral.Signals)
	}
	for _, scored := range lateral.Signals {
		if scored.Group != "lateral_drop_guest_to_all" {
			t.Fatalf("signal group = %q, want own signal ID for an ungrouped signal", scored.Group)
		}
		if math.Abs(scored.IDFNorm-1.0) > 1e-9 || scored.Idf <= 0 {
			t.Fatalf("signal idf = %v idf_norm = %v, want raw positive and normalized 1", scored.Idf, scored.IDFNorm)
		}
	}
}

func TestRepeatedObservationUsesEachBaseline(t *testing.T) {
	a := Signal{ID: "lateral_drop_guest_to_all", Value: 10, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	b := Signal{ID: "lateral_drop_guest_to_all", Value: 10, BaselineMedian: 5, FiresInBaseline: 50, BaselineWindows: 99}
	output, err := Score(goldenWindow(a, b))
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	idfA := math.Log(1 + 99)
	idfNormA := idfA / math.Log(100)
	idfB := math.Log(1 + 99.0/51.0)
	idfNormB := idfB / math.Log(100)
	wantX := idfNormA*1 + idfNormB*0.5
	if math.Abs(familyX(t, output, "lateral")-wantX) > 1e-9 {
		t.Fatalf("x = %v, want %v", familyX(t, output, "lateral"), wantX)
	}
	lateral := familyByName(t, output, "lateral")
	if len(lateral.Signals) != 2 || math.Abs(lateral.Signals[0].Idf-idfA) > 1e-9 || math.Abs(lateral.Signals[1].Idf-idfB) > 1e-9 {
		t.Fatalf("raw idf per observation = %+v, want %v then %v", lateral.Signals, idfA, idfB)
	}
	if math.Abs(lateral.Signals[0].IDFNorm-idfNormA) > 1e-9 || math.Abs(lateral.Signals[1].IDFNorm-idfNormB) > 1e-9 {
		t.Fatalf("normalized idf per observation = %+v, want %v then %v", lateral.Signals, idfNormA, idfNormB)
	}
}

func TestRepeatedObservationOrderIndependent(t *testing.T) {
	a := Signal{ID: "lateral_drop_guest_to_all", Value: 6.2972, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	b := Signal{ID: "lateral_drop_guest_to_all", Value: 1, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	c := Signal{ID: "endpoint_changes", Value: 1.4766, BaselineMedian: 0, FiresInBaseline: 0, BaselineWindows: 99}
	base := goldenWindow(a, b, c, a)
	canonical, err := Score(base)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	canonicalJSON, err := json.Marshal(canonical)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	reversed := base
	reversed.Signals = []Signal{base.Signals[3], base.Signals[2], base.Signals[1], base.Signals[0]}
	for seed := int64(1); seed <= 5; seed++ {
		shuffled := base
		shuffled.Signals = append([]Signal(nil), base.Signals...)
		rand.New(rand.NewSource(seed)).Shuffle(len(shuffled.Signals), func(i, j int) {
			shuffled.Signals[i], shuffled.Signals[j] = shuffled.Signals[j], shuffled.Signals[i]
		})
		output, err := Score(shuffled)
		if err != nil {
			t.Fatalf("Score shuffle %d: %v", seed, err)
		}
		encoded, err := json.Marshal(output)
		if err != nil {
			t.Fatalf("marshal shuffle %d: %v", seed, err)
		}
		if string(encoded) != string(canonicalJSON) {
			t.Fatalf("output depends on input order (seed %d):\n%s\n%s", seed, canonicalJSON, encoded)
		}
	}
	reversedOutput, err := Score(reversed)
	if err != nil {
		t.Fatalf("Score reversed: %v", err)
	}
	reversedJSON, err := json.Marshal(reversedOutput)
	if err != nil {
		t.Fatalf("marshal reversed: %v", err)
	}
	if string(reversedJSON) != string(canonicalJSON) {
		t.Fatalf("output depends on reversed input order:\n%s\n%s", canonicalJSON, reversedJSON)
	}
}

func familyByName(t *testing.T, output Output, id string) FamilyScore {
	t.Helper()
	for _, family := range output.Families {
		if family.ID == id {
			return family
		}
	}
	t.Fatalf("family %q not found", id)
	return FamilyScore{}
}

func familyX(t *testing.T, output Output, id string) float64 {
	t.Helper()
	return familyByName(t, output, id).X
}

func TestBandBoundaries(t *testing.T) {
	bands := Bands{IgnoreBelow: 15, GreyBelow: 40}
	tests := []struct {
		score float64
		want  string
	}{
		{score: 0, want: BandIgnore},
		{score: 14.999, want: BandIgnore},
		{score: 15, want: BandGrey},
		{score: 39.999, want: BandGrey},
		{score: 40, want: BandSendDirect},
		{score: 100, want: BandSendDirect},
	}
	for _, tc := range tests {
		if got := bandForScore(tc.score, bands); got != tc.want {
			t.Fatalf("bandForScore(%v) = %q, want %q", tc.score, got, tc.want)
		}
	}
}

func TestMaintenanceSuppressesAvailabilityFloor(t *testing.T) {
	window := goldenWindow(obs("service_down", 1))
	window.PeersInvolved = map[string]int{"availability": 1}
	window.Context.MaintenanceWindow = true
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.FloorApplied || output.Band != BandIgnore || output.Score != 0 {
		t.Fatalf("maintenance must suppress availability and its floor: %+v", output)
	}
	if len(output.Filters) != 1 || output.Filters[0].ID != FilterMaintenanceWindow {
		t.Fatalf("filters = %+v, want maintenance_window", output.Filters)
	}
	if len(output.Filters[0].Families) != 1 || output.Filters[0].Families[0] != "availability" {
		t.Fatalf("filtered families = %v, want availability", output.Filters[0].Families)
	}
	foundSignal := false
	for _, signal := range output.Filters[0].Signals {
		if signal == "service_down" {
			foundSignal = true
		}
	}
	if !foundSignal {
		t.Fatalf("filtered signals = %v, want service_down", output.Filters[0].Signals)
	}
}

func TestConfidenceWithinRange(t *testing.T) {
	t.Run("empty window", func(t *testing.T) {
		output, err := Score(Window{})
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.Confidence != 0 {
			t.Fatalf("confidence = %v, want 0", output.Confidence)
		}
	})
	t.Run("full window", func(t *testing.T) {
		window := goldenWindow(
			obs("lateral_drop_guest_to_all", 6.2972),
			obs("endpoint_changes", 1.4766),
			obs("rx_spike", 1500000),
		)
		window.DurationSeconds = 300
		window.Samples = 12
		window.PeersInvolved = map[string]int{"lateral": 4, "identity": 4, "data_movement": 4}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.Confidence < 0 || output.Confidence > 1 || math.Abs(output.Confidence-1) > 1e-9 {
			t.Fatalf("full confidence = %v, want 1", output.Confidence)
		}
	})
	t.Run("extreme window", func(t *testing.T) {
		window := goldenWindow(obs("lateral_drop_guest_to_all", 1e300))
		window.DurationSeconds = 1 << 30
		window.Samples = 1 << 30
		window.PeersInvolved = map[string]int{"lateral": 1 << 30}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.Confidence < 0 || output.Confidence > 1 {
			t.Fatalf("confidence = %v, out of [0,1]", output.Confidence)
		}
		if math.IsNaN(output.Score) || math.IsInf(output.Score, 0) {
			t.Fatalf("score = %v, want finite", output.Score)
		}
	})
}

func TestUncalibratedFloorSignals(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	uncalibratedSignal := func(id string, value float64) Signal {
		signal := obs(id, value)
		signal.BaselineWindows = 0
		return signal
	}

	t.Run("mirror drop with zero history is send_direct", func(t *testing.T) {
		window := goldenWindow(uncalibratedSignal("mirror_drop_server_to_admin", 5))
		window.PeersInvolved = map[string]int{"isolation_breach": 1}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if !output.Uncalibrated || !output.FloorApplied || output.Band != BandSendDirect {
			t.Fatalf("output = %+v, want uncalibrated send_direct with floor", output)
		}
		if output.Score <= 0 {
			t.Fatalf("score = %v, want positive", output.Score)
		}
		iso := familyByName(t, output, "isolation_breach")
		if len(iso.Signals) != 1 || math.Abs(iso.Signals[0].IDFNorm-cfg.IDFFloorUncalibrated) > 1e-9 || iso.Signals[0].Idf != 0 {
			t.Fatalf("isolation signals = %+v, want raw idf 0 and idf_norm floor %v", iso.Signals, cfg.IDFFloorUncalibrated)
		}
	})

	t.Run("lateral with zero history floors to grey", func(t *testing.T) {
		window := goldenWindow(uncalibratedSignal("lateral_drop_guest_to_all", 100))
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if !output.Uncalibrated || !output.FloorApplied || output.Band != BandGrey || output.FloorFamily != "lateral" {
			t.Fatalf("output = %+v, want uncalibrated grey lateral floor", output)
		}
		if output.Score <= 0 {
			t.Fatalf("score = %v, want positive", output.Score)
		}
		lateralFamily := familyByName(t, output, "lateral")
		if len(lateralFamily.Signals) != 1 || math.Abs(lateralFamily.Signals[0].IDFNorm-cfg.IDFFloorUncalibrated) > 1e-9 || lateralFamily.Signals[0].Idf != 0 {
			t.Fatalf("lateral signals = %+v, want raw idf 0 and idf_norm floor %v", lateralFamily.Signals, cfg.IDFFloorUncalibrated)
		}
	})

	t.Run("availability floor signal with zero history is send_direct", func(t *testing.T) {
		window := goldenWindow(uncalibratedSignal("service_down", 1))
		window.PeersInvolved = map[string]int{"availability": 1}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if !output.Uncalibrated || !output.FloorApplied || output.Band != BandSendDirect {
			t.Fatalf("output = %+v, want uncalibrated availability send_direct", output)
		}
	})

	t.Run("availability non-floor signal with zero history is ignore", func(t *testing.T) {
		window := goldenWindow(uncalibratedSignal("wireguard_scrape_failure", 1))
		window.PeersInvolved = map[string]int{"availability": 1}
		output, err := Score(window)
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if !output.Uncalibrated || output.FloorApplied || output.Band != BandIgnore || output.Score != 0 {
			t.Fatalf("output = %+v, want uncalibrated ignore", output)
		}
	})
}

func TestFloorFamily(t *testing.T) {
	tests := []struct {
		name   string
		window Window
		want   string
	}{
		{name: "isolation", window: goldenWindow(obs("mirror_drop_server_to_admin", 5)), want: "isolation_breach"},
		{name: "availability", window: goldenWindow(obs("service_down", 1)), want: "availability"},
		{name: "lateral", window: goldenWindow(obs("lateral_drop_guest_to_all", 6.2972)), want: "lateral"},
		{name: "lateral below threshold", window: goldenWindow(obs("lateral_drop_guest_to_all", 3)), want: ""},
		{name: "none", window: goldenWindow(obs("rx_spike", 1500000)), want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			output, err := Score(tc.window)
			if err != nil {
				t.Fatalf("Score: %v", err)
			}
			if output.FloorFamily != tc.want {
				t.Fatalf("floor family = %q, want %q", output.FloorFamily, tc.want)
			}
		})
	}
}

func TestEndpointChangeAloneIsIgnore(t *testing.T) {
	window := goldenWindow(obs("endpoint_changes", 4), obs("new_endpoint", 1))
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	identity := familyByName(t, output, "identity")
	if math.Abs(identity.X-1.0) > 1e-9 {
		t.Fatalf("identity x = %v, want 1.0 (group max of two endpoint signals)", identity.X)
	}
	if output.Band != BandIgnore || output.FloorApplied {
		t.Fatalf("one endpoint change band = %q floor = %v, want ignore without floor", output.Band, output.FloorApplied)
	}
	if len(identity.Signals) != 2 {
		t.Fatalf("identity signals = %+v, want both endpoint observations", identity.Signals)
	}
	for _, scored := range identity.Signals {
		if scored.Group != "endpoint_churn" {
			t.Fatalf("endpoint signal group = %q, want endpoint_churn", scored.Group)
		}
	}
}

func TestIdentityDataLateralReachGrey(t *testing.T) {
	window := goldenWindow(
		obs("endpoint_changes", 2),
		obs("lateral_drop_guest_to_all", 10),
		obs("rx_spike", 1500000),
		obs("tx_spike", 500000),
	)
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.Band != BandGrey || !output.FloorApplied || output.FloorFamily != "lateral" {
		t.Fatalf("identity + data_movement + lateral band = %q floor = %v family = %q, want grey with lateral floor", output.Band, output.FloorApplied, output.FloorFamily)
	}
}

func TestFloorsStillSendDirectWithNormalizedIDF(t *testing.T) {
	t.Run("isolation", func(t *testing.T) {
		output, err := Score(goldenWindow(obs("mirror_drop_server_to_admin", 2.1715)))
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if !output.FloorApplied || output.Band != BandSendDirect || output.FloorFamily != "isolation_breach" {
			t.Fatalf("isolation = %+v, want send_direct isolation floor", output)
		}
	})
	for _, id := range []string{"service_down", "always_on_silent", "config_sync_failure"} {
		t.Run("availability "+id, func(t *testing.T) {
			output, err := Score(goldenWindow(obs(id, 1)))
			if err != nil {
				t.Fatalf("Score: %v", err)
			}
			if !output.FloorApplied || output.Band != BandSendDirect || output.FloorFamily != "availability" {
				t.Fatalf("availability %s = %+v, want send_direct availability floor", id, output)
			}
		})
	}
}

func TestDiskUsedHighUsesAbsoluteLevelFloor(t *testing.T) {
	window := Window{
		Minutes:         5,
		Signals:         []Signal{{ID: "disk_used_high", Value: 0.49, BaselineMedian: 0.7, BaselineWindows: 99}},
		PeersInvolved:   map[string]int{"host_stress": 1},
		DurationSeconds: 300,
		Samples:         12,
	}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.Band != BandIgnore {
		t.Fatalf("disk 0.49 band = %q, want ignore", output.Band)
	}
	found := false
	for _, family := range output.Families {
		if family.ID != "host_stress" {
			continue
		}
		found = true
		if family.X != 0 || family.Score != 0 {
			t.Fatalf("host_stress at disk 0.49: x=%v score=%v, want 0", family.X, family.Score)
		}
		for _, signal := range family.Signals {
			if signal.ID == "disk_used_high" {
				if signal.Intensity != 0 {
					t.Fatalf("disk_used_high intensity at 0.49 = %v, want 0", signal.Intensity)
				}
				if signal.IDFNorm != 1 {
					t.Fatalf("disk_used_high idf_norm at 99 baseline windows = %v, want 1", signal.IDFNorm)
				}
			}
		}
	}
	if !found {
		t.Fatal("host_stress family missing")
	}

	// The same absolute floor makes 85 % the full-scale value for the
	// unchanged 0.15 scale.
	window.Signals = []Signal{{ID: "disk_used_high", Value: 0.85, BaselineMedian: 0.7, BaselineWindows: 99}}
	output, err = Score(window)
	if err != nil {
		t.Fatalf("Score at 0.85: %v", err)
	}
	for _, family := range output.Families {
		if family.ID != "host_stress" {
			continue
		}
		if family.X != 1 {
			t.Fatalf("host_stress x at disk 0.85 = %v, want 1", family.X)
		}
		for _, signal := range family.Signals {
			if signal.ID == "disk_used_high" && signal.Intensity != 1 {
				t.Fatalf("disk_used_high intensity at 0.85 = %v, want 1", signal.Intensity)
			}
		}
	}
}

func TestSinglePeerIdentityStaysBelowGrey(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	identityIDs := make([]string, 0, len(cfg.Families["identity"]))
	for _, id := range cfg.Families["identity"] {
		// admin_desktop_new_endpoint has its own grey floor and is covered by
		// TestAdminDesktopNewEndpointGreyFloor.
		if id == "admin_desktop_new_endpoint" {
			continue
		}
		identityIDs = append(identityIDs, id)
	}
	signals := make([]Signal, 0, len(identityIDs))
	for _, id := range identityIDs {
		signals = append(signals, Signal{
			ID:              id,
			Value:           cfg.Scales[id], // baseline 0 and idf_norm 1 make intensity 1
			BaselineMedian:  0,
			BaselineWindows: 99,
		})
	}
	window := Window{
		Minutes:         5,
		Signals:         signals,
		PeersInvolved:   map[string]int{"identity": 1},
		DurationSeconds: 300,
		Samples:         12,
	}
	output, err := cfg.Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}

	// Derive the expected identity score from the loaded config: each signal
	// contributes 1, grouped signals use their group maximum, and the family
	// score applies saturation and the family weight.
	groupMax := make(map[string]float64)
	for _, id := range identityIDs {
		group := cfg.Groups[id]
		if group == "" {
			group = id
		}
		if groupMax[group] < 1 {
			groupMax[group] = 1
		}
	}
	x := 0.0
	for _, value := range groupMax {
		x += value
	}
	expected := cfg.Weights["identity"] * (x / (x + cfg.SaturationK))

	var identity *FamilyScore
	for i := range output.Families {
		if output.Families[i].ID == "identity" {
			identity = &output.Families[i]
			break
		}
	}
	if identity == nil {
		t.Fatal("identity family missing")
	}
	for _, signal := range identity.Signals {
		if signal.Intensity != 1 || signal.IDFNorm != 1 {
			t.Fatalf("identity signal %q intensity=%v idf_norm=%v, want 1/1", signal.ID, signal.Intensity, signal.IDFNorm)
		}
	}
	if math.Abs(identity.X-x) > 1e-9 {
		t.Fatalf("identity x = %v, want %v from config groups", identity.X, x)
	}
	if math.Abs(identity.Score-expected) > 1e-9 {
		t.Fatalf("identity score = %v, want config-derived %v", identity.Score, expected)
	}
	// IgnoreBelow is the first score in the grey band; the user-visible
	// threshold is loaded from config, not hardcoded.
	if identity.Score >= cfg.Bands.IgnoreBelow {
		t.Fatalf("single-peer identity score %v reached grey threshold %v", identity.Score, cfg.Bands.IgnoreBelow)
	}
	if output.Band != BandIgnore {
		t.Fatalf("single-peer identity band = %q, want ignore", output.Band)
	}
}

func TestLateralGreyFloor(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	scale := cfg.Scales["lateral_drop_guest_to_all"]

	window := goldenWindow(obs("lateral_drop_guest_to_all", scale))
	output, err := cfg.Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	lateral := familyByName(t, output, "lateral")
	if math.Abs(lateral.X-1) > 1e-9 {
		t.Fatalf("lateral x = %v, want 1 at full intensity and idf_norm 1", lateral.X)
	}
	if len(lateral.Signals) != 1 || lateral.Signals[0].Intensity != 1 || lateral.Signals[0].IDFNorm != 1 {
		t.Fatalf("lateral signals = %+v, want one observation at intensity 1 and idf_norm 1", lateral.Signals)
	}
	if output.Band != BandGrey || !output.FloorApplied || output.FloorFamily != "lateral" {
		t.Fatalf("output = band %q floor %v family %q, want grey with lateral floor", output.Band, output.FloorApplied, output.FloorFamily)
	}
	if output.Score >= cfg.Bands.IgnoreBelow {
		t.Fatalf("lateral score %v reached ignore_below %v; the floor is proving necessary", output.Score, cfg.Bands.IgnoreBelow)
	}
	expected := cfg.Weights["lateral"] * (1 / (1 + cfg.SaturationK))
	if math.Abs(output.Score-expected) > 1e-9 {
		t.Fatalf("lateral score = %v, want config-derived %v", output.Score, expected)
	}

	// A family X of 0.3 stays below the 0.5 placeholder floor threshold.
	window = goldenWindow(obs("lateral_drop_guest_to_all", scale*0.3))
	output, err = cfg.Score(window)
	if err != nil {
		t.Fatalf("Score at x=0.3: %v", err)
	}
	lateral = familyByName(t, output, "lateral")
	if math.Abs(lateral.X-0.3) > 1e-9 {
		t.Fatalf("lateral x = %v, want 0.3", lateral.X)
	}
	if output.Band != BandIgnore || output.FloorApplied || output.FloorFamily != "" {
		t.Fatalf("output at x=0.3 = band %q floor %v family %q, want ignore without floor", output.Band, output.FloorApplied, output.FloorFamily)
	}

	// The isolation send_direct floor remains first when both families fire.
	window = goldenWindow(obs("lateral_drop_guest_to_all", scale), obs("mirror_drop_server_to_admin", cfg.Scales["mirror_drop_server_to_admin"]))
	output, err = cfg.Score(window)
	if err != nil {
		t.Fatalf("Score with isolation: %v", err)
	}
	if output.Band != BandSendDirect || !output.FloorApplied || output.FloorFamily != "isolation_breach" {
		t.Fatalf("lateral + isolation = band %q floor %v family %q, want send_direct isolation floor", output.Band, output.FloorApplied, output.FloorFamily)
	}
}

func TestAdminDesktopNewEndpointGreyFloor(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	baseWindow := func(signals ...Signal) Window {
		return Window{
			Minutes:         5,
			Signals:         signals,
			PeersInvolved:   map[string]int{"identity": 1, "isolation_breach": 1},
			DurationSeconds: 300,
			Samples:         12,
		}
	}
	adminOn := Signal{ID: "admin_desktop_new_endpoint", Value: cfg.Scales["admin_desktop_new_endpoint"], BaselineMedian: 0, BaselineWindows: 99}
	adminOff := adminOn
	adminOff.Value = 0
	newEndpoint := Signal{ID: "new_endpoint", Value: cfg.Scales["new_endpoint"], BaselineMedian: 0, BaselineWindows: 99}
	isolation := Signal{ID: "mirror_drop_server_to_admin", Value: cfg.Scales["mirror_drop_server_to_admin"], BaselineMedian: 0, BaselineWindows: 99}

	t.Run("admin new endpoint alone floors to grey below ignore threshold", func(t *testing.T) {
		output, err := cfg.Score(baseWindow(adminOn))
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.Band != BandGrey || !output.FloorApplied || output.FloorFamily != "identity" {
			t.Fatalf("output = band %q floor %v family %q, want grey identity floor", output.Band, output.FloorApplied, output.FloorFamily)
		}
		if output.Score >= cfg.Bands.IgnoreBelow {
			t.Fatalf("admin new endpoint score %v reached ignore_below %v; the floor is not proving necessary", output.Score, cfg.Bands.IgnoreBelow)
		}
		expected := cfg.Weights["identity"] * (1 / (1 + cfg.SaturationK))
		if math.Abs(output.Score-expected) > 1e-9 {
			t.Fatalf("admin new endpoint score = %v, want config-derived %v", output.Score, expected)
		}
	})

	t.Run("zero admin new endpoint does not floor", func(t *testing.T) {
		output, err := cfg.Score(baseWindow(adminOff))
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.FloorApplied || output.Band != BandIgnore {
			t.Fatalf("output = band %q floor %v, want ignore without floor", output.Band, output.FloorApplied)
		}
	})

	t.Run("isolation floor still wins", func(t *testing.T) {
		output, err := cfg.Score(baseWindow(adminOn, isolation))
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.Band != BandSendDirect || !output.FloorApplied || output.FloorFamily != "isolation_breach" {
			t.Fatalf("output = band %q floor %v family %q, want send_direct isolation floor", output.Band, output.FloorApplied, output.FloorFamily)
		}
	})

	t.Run("new endpoint alone remains ignore", func(t *testing.T) {
		output, err := cfg.Score(baseWindow(newEndpoint))
		if err != nil {
			t.Fatalf("Score: %v", err)
		}
		if output.FloorApplied || output.Band != BandIgnore {
			t.Fatalf("output = band %q floor %v, want ignore without floor", output.Band, output.FloorApplied)
		}
	})
}
