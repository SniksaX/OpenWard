// Command wardbell-replay replays the synthetic trace set through the
// deterministic Wardbell scorer, prints per-scenario results, a breakdown for
// every known-gap scenario, and checks the golden file and the gate. It never
// calls a model.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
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

	// Known gaps live in the golden file. Preserve them across -update and
	// require the golden file on a normal replay.
	var expected wardbell.Golden
	hasExpected := false
	goldenData, readErr := os.ReadFile(goldenPath)
	if readErr == nil {
		expected, err = wardbell.ParseGolden(goldenData)
		if err != nil {
			return err
		}
		hasExpected = true
		actual.KnownGaps = expected.KnownGaps
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return fmt.Errorf("read golden: %w", readErr)
	}
	if !update && !hasExpected {
		return fmt.Errorf("read golden: %w", readErr)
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

	tracesByScenario := make(map[string]wardbell.GoldenTrace, len(actual.Traces))
	for _, trace := range actual.Traces {
		tracesByScenario[trace.Scenario] = trace
	}
	for _, gap := range actual.KnownGaps {
		trace, ok := tracesByScenario[gap.Scenario]
		if !ok {
			continue
		}
		fmt.Printf("breakdown scenario=%s expected_band=%s actual_band=%s score=%.2f:\n", gap.Scenario, gap.ExpectedBand, trace.Band, trace.Score)
		output := wardbell.Output{Families: trace.Families}
		for _, family := range wardbell.ContributingBreakdown(trace.Window, output) {
			fmt.Printf("  family=%s x=%.4f score=%.2f\n", family.ID, family.X, family.Score)
			for _, signal := range family.Signals {
				fmt.Printf("    signal=%s value=%g baseline_median=%g idf=%.4f idf_norm=%.4f intensity=%.4f group=%s\n",
					signal.ID, signal.Value, signal.BaselineMedian, signal.Idf, signal.IDFNorm, signal.Intensity, signal.Group)
			}
		}
	}

	for _, report := range wardbell.KnownGapReports(actual) {
		fmt.Println(report)
	}
	gate := wardbell.GateFailures(actual)
	for _, failure := range gate {
		fmt.Println("GATE FAIL:", failure)
	}
	knownGaps := wardbell.KnownGapList(actual)
	if len(knownGaps) == 0 {
		fmt.Println("known gaps: none")
	} else {
		fmt.Println("known gaps:")
		for _, line := range knownGaps {
			fmt.Println("  " + line)
		}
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
			return fmt.Errorf("gate failed with %d issue(s)", len(gate))
		}
		return nil
	}

	diffs := wardbell.CompareGolden(expected, actual)
	for _, diff := range diffs {
		fmt.Println("DIFF:", diff)
	}
	if len(diffs) > 0 {
		return fmt.Errorf("golden differences: %d (run with -update after a deliberate retune)", len(diffs))
	}
	if len(gate) > 0 {
		return fmt.Errorf("gate failed with %d issue(s)", len(gate))
	}
	fmt.Println("wardbell replay passed")
	return nil
}
