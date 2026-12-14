// Command wardbell-replay replays the synthetic trace set through the
// deterministic Wardbell scorer, prints per-scenario results and checks the
// golden file and the gate. It never calls a model.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"openward/src/wardbell"
)

func main() {
	tracesPath := flag.String("traces", "src/wardbell/testdata/synthetic-traces.jsonl", "synthetic trace JSON Lines file")
	goldenPath := flag.String("golden", "src/wardbell/testdata/synthetic-replay.golden.json", "golden baseline file")
	update := flag.Bool("update", false, "rewrite the golden baseline with the current scores and bands")
	flag.Parse()

	if err := run(*tracesPath, *goldenPath, *update); err != nil {
		fmt.Fprintln(os.Stderr, "wardbell replay:", err)
		os.Exit(1)
	}
}

func run(tracesPath, goldenPath string, update bool) error {
	tracesData, err := os.ReadFile(tracesPath)
	if err != nil {
		return fmt.Errorf("read traces: %w", err)
	}
	traces, err := wardbell.ReadTraces(bytes.NewReader(tracesData))
	if err != nil {
		return err
	}
	actual, err := wardbell.BuildGolden(traces)
	if err != nil {
		return err
	}

	for _, trace := range actual.Traces {
		filters := ""
		for i, filter := range trace.Filters {
			if i > 0 {
				filters += ","
			}
			filters += filter.ID
		}
		if filters == "" {
			filters = "none"
		}
		fmt.Printf("scenario=%s label=%s band=%s score=%.2f confidence=%.2f floor=%t filters=%s\n",
			trace.Scenario, trace.Label, trace.Band, trace.Score, trace.Confidence, trace.FloorApplied, filters)
	}

	gate := wardbell.GateFailures(actual)
	for _, failure := range gate {
		fmt.Println("GATE FAIL:", failure)
	}

	if update {
		encoded, err := json.MarshalIndent(actual, "", "  ")
		if err != nil {
			return fmt.Errorf("encode golden: %w", err)
		}
		encoded = append(encoded, '\n')
		if err := os.WriteFile(goldenPath, encoded, 0o644); err != nil {
			return fmt.Errorf("write golden: %w", err)
		}
		fmt.Println("golden updated:", goldenPath)
		if len(gate) > 0 {
			return fmt.Errorf("gate failed with %d real scenarios in the ignore band", len(gate))
		}
		return nil
	}

	goldenData, err := os.ReadFile(goldenPath)
	if err != nil {
		return fmt.Errorf("read golden: %w", err)
	}
	expected, err := wardbell.ParseGolden(goldenData)
	if err != nil {
		return err
	}
	diffs := wardbell.CompareGolden(expected, actual)
	for _, diff := range diffs {
		fmt.Println("DIFF:", diff)
	}
	if len(diffs) > 0 {
		return fmt.Errorf("golden differences: %d (run with -update after a deliberate retune)", len(diffs))
	}
	if len(gate) > 0 {
		return fmt.Errorf("gate failed with %d real scenarios in the ignore band", len(gate))
	}
	fmt.Println("wardbell replay passed")
	return nil
}
