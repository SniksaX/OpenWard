package wardbell

import (
	"math"
	"testing"
)

func TestConfidenceUsesOnlyContributingPeers(t *testing.T) {
	window := goldenWindow(obs("endpoint_changes", 1.4766))
	window.PeersInvolved["availability"] = 4
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if output.Confidence >= 1 {
		t.Fatalf("one involved peer confidence = %v, want below 1", output.Confidence)
	}
	if math.Abs(output.Confidence-0.65) > 1e-9 {
		t.Fatalf("one involved peer confidence = %v, want 0.65 (non-contributing availability peers ignored)", output.Confidence)
	}
}

func TestConfidenceFullWeightedMaximum(t *testing.T) {
	window := goldenWindow(
		obs("lateral_drop_guest_to_all", 6.2972),
		obs("endpoint_changes", 1.4766),
		obs("rx_spike", 1500000),
	)
	window.DurationSeconds = 300
	window.Samples = 12
	window.PeersInvolved = map[string]int{"lateral": 4, "identity": 4, "data_movement": 4}
	window.FamilyDurationSeconds = map[string]int{"lateral": 300, "identity": 300, "data_movement": 300}
	window.FamilySamples = map[string]int{"lateral": 12, "identity": 12, "data_movement": 12}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	if math.Abs(output.Confidence-1) > 1e-9 {
		t.Fatalf("4 peers, 300 s, 12 samples, 3 families confidence = %v, want 1", output.Confidence)
	}
}

func TestConfidenceAvailabilityDropsPeersAndRenormalizes(t *testing.T) {
	window := goldenWindow(obs("service_down", 1))
	window.PeersInvolved["availability"] = 4
	window.DurationSeconds = 300
	window.Samples = 12
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	// Without the peers weight the remaining weights are duration 0.3,
	// samples 0.2 and families 0.3, and one fired family is 1/3.
	want := (0.3 + 0.2 + 0.3*(1.0/3.0)) / 0.8
	if math.Abs(output.Confidence-want) > 1e-9 {
		t.Fatalf("availability confidence = %v, want %v", output.Confidence, want)
	}
}

func TestConfidenceUsesFamilyDurationAndSamples(t *testing.T) {
	window := goldenWindow(obs("endpoint_changes", 1.4766))
	window.FamilyDurationSeconds = map[string]int{"identity": 60}
	window.FamilySamples = map[string]int{"identity": 1}
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	// duration 60/300 = 0.2, peers 1/4 = 0.25, samples 1/12, families 1/3.
	want := 0.2*0.3 + 0.25*0.2 + (1.0/12.0)*0.2 + (1.0/3.0)*0.3
	if math.Abs(output.Confidence-want) > 1e-9 {
		t.Fatalf("per-family confidence = %v, want %v", output.Confidence, want)
	}
}
