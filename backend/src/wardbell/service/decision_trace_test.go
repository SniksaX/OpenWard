package service

import (
	"math"
	"testing"

	"openward/src/wardbell"
)

func TestTraceSignalsAggregatesRepeatedSignal(t *testing.T) {
	window := wardbell.Window{
		Minutes: 5,
		Signals: []wardbell.Signal{
			{ID: "endpoint_changes", Value: 2, BaselineMedian: 0, BaselineWindows: 99},
			{ID: "endpoint_changes", Value: 4, BaselineMedian: 0, BaselineWindows: 99},
		},
		PeersInvolved:   map[string]int{"identity": 1},
		DurationSeconds: 300,
		Samples:         12,
	}
	output, err := wardbell.Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	var sum float64
	for _, family := range output.Families {
		for _, signal := range family.Signals {
			sum += signal.X
		}
	}
	signals := traceSignals(window, output)
	if len(signals) != 1 {
		t.Fatalf("trace signals = %+v, want one aggregated signal ID", signals)
	}
	if signals[0].Name != "endpoint_changes" || signals[0].Family != "identity" {
		t.Fatalf("trace signal = %+v", signals[0])
	}
	if math.Abs(signals[0].X-sum) > 1e-9 {
		t.Fatalf("trace signal x = %v, want sum %v of both observations", signals[0].X, sum)
	}
	families := traceFamilies(output)
	if len(families) != 1 || families[0].Name != "identity" || families[0].ID != "" || len(families[0].Signals) != 0 {
		t.Fatalf("trace families = %+v, want one compact identity family", families)
	}
}
