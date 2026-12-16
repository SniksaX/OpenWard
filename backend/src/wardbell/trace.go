package wardbell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

// Trace labels are closed.
const (
	LabelReal   = "real"
	LabelBenign = "benign"
)

// scenarioOrder is the closed set of synthetic scenario families from the
// Wardbell design document.
var scenarioOrder = []string{
	"server_pings_user",
	"port_scan_guest_or_employee",
	"stolen_key_new_endpoint",
	"tunnel_or_service_down",
	"large_legitimate_download",
	"laptop_sleep",
	"self_healing_blip",
	"planned_maintenance",
}

var scenarioLabels = map[string]string{
	"server_pings_user":           LabelReal,
	"port_scan_guest_or_employee": LabelReal,
	"stolen_key_new_endpoint":     LabelReal,
	"tunnel_or_service_down":      LabelReal,
	"large_legitimate_download":   LabelBenign,
	"laptop_sleep":                LabelBenign,
	"self_healing_blip":           LabelBenign,
	"planned_maintenance":         LabelBenign,
}

// ScenarioNames returns the scenario order.
func ScenarioNames() []string {
	return append([]string(nil), scenarioOrder...)
}

// Trace is one synthetic replay record. Synthetic must be true in every record;
// labels are assigned by construction from the scenario name.
type Trace struct {
	Synthetic bool   `json:"synthetic"`
	Scenario  string `json:"scenario"`
	Label     string `json:"label"`
	Window    Window `json:"window"`
}

// Validate checks the synthetic marker, scenario name and by-construction label.
func (t Trace) Validate() error {
	if !t.Synthetic {
		return errors.New("wardbell: trace must be marked synthetic")
	}
	expected, ok := scenarioLabels[t.Scenario]
	if !ok {
		return fmt.Errorf("wardbell: unknown scenario %q", t.Scenario)
	}
	if t.Label != expected {
		return fmt.Errorf("wardbell: scenario %q must have label %q, got %q", t.Scenario, expected, t.Label)
	}
	return nil
}

// ParseTraceLine parses one strict JSON trace line.
func ParseTraceLine(line []byte) (Trace, error) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return Trace{}, errors.New("wardbell: empty trace line")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var trace Trace
	if err := decoder.Decode(&trace); err != nil {
		return Trace{}, fmt.Errorf("wardbell: trace: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Trace{}, errors.New("wardbell: trailing data after trace")
	}
	if err := trace.Validate(); err != nil {
		return Trace{}, err
	}
	return trace, nil
}

// ReadTraces reads JSON Lines synthetic traces.
func ReadTraces(reader io.Reader) ([]Trace, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	traces := make([]Trace, 0)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		trace, err := ParseTraceLine([]byte(line))
		if err != nil {
			return nil, err
		}
		traces = append(traces, trace)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("wardbell: read traces: %w", err)
	}
	if len(traces) == 0 {
		return nil, errors.New("wardbell: no traces found")
	}
	return traces, nil
}

// EncodeTraces renders traces as JSON Lines.
func EncodeTraces(traces []Trace) ([]byte, error) {
	var buffer bytes.Buffer
	for _, trace := range traces {
		line, err := json.Marshal(trace)
		if err != nil {
			return nil, fmt.Errorf("wardbell: encode trace: %w", err)
		}
		buffer.Write(line)
		buffer.WriteByte('\n')
	}
	return buffer.Bytes(), nil
}

// GoldenTrace stores the computed score inputs and expected band for one trace.
type GoldenTrace struct {
	Scenario     string              `json:"scenario"`
	Label        string              `json:"label"`
	Band         string              `json:"band"`
	Score        float64             `json:"score"`
	Confidence   float64             `json:"confidence"`
	FloorApplied bool                `json:"floor_applied"`
	Window       Window              `json:"window"`
	Families     []FamilyScore       `json:"families"`
	Filters      []FilterApplication `json:"filters"`
}

// KnownGap declares a scenario whose intended expected band is not reached yet.
// ExpectedBand is the intended band; a known gap may be in a lower band without
// failing the gate, but meeting ExpectedBand fails the gate and must be removed.
type KnownGap struct {
	Scenario     string `json:"scenario"`
	ExpectedBand string `json:"expected_band"`
	Reason       string `json:"reason"`
}

// Golden is the synthetic replay baseline. Any band or score input change makes
// the replay fail until the golden file is updated deliberately.
type Golden struct {
	Synthetic    bool          `json:"synthetic"`
	Placeholders bool          `json:"placeholders"`
	Traces       []GoldenTrace `json:"traces"`
	KnownGaps    []KnownGap    `json:"known_gaps"`
}

// BuildGolden scores every trace with the deterministic scorer. No model runs.
func BuildGolden(traces []Trace) (Golden, error) {
	cfg, err := DefaultConfig()
	if err != nil {
		return Golden{}, err
	}
	golden := Golden{Synthetic: true, Placeholders: true, Traces: make([]GoldenTrace, 0, len(traces)), KnownGaps: make([]KnownGap, 0)}
	for _, trace := range traces {
		if err := trace.Validate(); err != nil {
			return Golden{}, err
		}
		output, err := cfg.Score(trace.Window)
		if err != nil {
			return Golden{}, fmt.Errorf("wardbell: scenario %q: %w", trace.Scenario, err)
		}
		golden.Traces = append(golden.Traces, GoldenTrace{
			Scenario:     trace.Scenario,
			Label:        trace.Label,
			Band:         output.Band,
			Score:        output.Score,
			Confidence:   output.Confidence,
			FloorApplied: output.FloorApplied,
			Window:       trace.Window,
			Families:     output.Families,
			Filters:      output.Filters,
		})
	}
	return golden, nil
}

// ParseGolden parses and validates a golden file strictly.
func ParseGolden(data []byte) (Golden, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var golden Golden
	if err := decoder.Decode(&golden); err != nil {
		return Golden{}, fmt.Errorf("wardbell: golden: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Golden{}, errors.New("wardbell: trailing data after golden")
	}
	if !golden.Synthetic || !golden.Placeholders {
		return Golden{}, errors.New("wardbell: golden must be marked synthetic and placeholders")
	}
	if len(golden.Traces) == 0 {
		return Golden{}, errors.New("wardbell: golden has no traces")
	}
	if err := golden.ValidateKnownGaps(); err != nil {
		return Golden{}, err
	}
	return golden, nil
}

// ValidateKnownGaps checks that every known gap names a real trace, is unique
// and has a closed expected band and a one-line reason.
func (g Golden) ValidateKnownGaps() error {
	traces := make(map[string]GoldenTrace, len(g.Traces))
	for _, trace := range g.Traces {
		traces[trace.Scenario] = trace
	}
	seen := make(map[string]bool, len(g.KnownGaps))
	for _, gap := range g.KnownGaps {
		trace, ok := traces[gap.Scenario]
		if !ok {
			return fmt.Errorf("wardbell: known gap %q has no trace", gap.Scenario)
		}
		if trace.Label != LabelReal {
			return fmt.Errorf("wardbell: known gap %q must be a real scenario", gap.Scenario)
		}
		if seen[gap.Scenario] {
			return fmt.Errorf("wardbell: duplicate known gap %q", gap.Scenario)
		}
		seen[gap.Scenario] = true
		if gap.ExpectedBand != BandGrey && gap.ExpectedBand != BandSendDirect {
			return fmt.Errorf("wardbell: known gap %q expected_band must be grey or send_direct, got %q", gap.Scenario, gap.ExpectedBand)
		}
		if strings.TrimSpace(gap.Reason) == "" || strings.ContainsAny(gap.Reason, "\n\r") {
			return fmt.Errorf("wardbell: known gap %q needs a one-line reason", gap.Scenario)
		}
	}
	return nil
}

func bandRank(band string) (int, error) {
	switch band {
	case BandIgnore:
		return 0, nil
	case BandGrey:
		return 1, nil
	case BandSendDirect:
		return 2, nil
	default:
		return 0, fmt.Errorf("unknown band %q", band)
	}
}

// knownGapMap is a helper over validated known gaps.
func knownGapMap(g Golden) map[string]KnownGap {
	gaps := make(map[string]KnownGap, len(g.KnownGaps))
	for _, gap := range g.KnownGaps {
		gaps[gap.Scenario] = gap
	}
	return gaps
}

// KnownGapReports returns one KNOWN GAP line for each known gap that still
// misses its intended expected band.
func KnownGapReports(g Golden) []string {
	traces := make(map[string]GoldenTrace, len(g.Traces))
	for _, trace := range g.Traces {
		traces[trace.Scenario] = trace
	}
	reports := make([]string, 0, len(g.KnownGaps))
	for _, gap := range g.KnownGaps {
		trace, ok := traces[gap.Scenario]
		if !ok {
			reports = append(reports, fmt.Sprintf("KNOWN GAP: scenario %q has no trace", gap.Scenario))
			continue
		}
		actual, errActual := bandRank(trace.Band)
		expected, errExpected := bandRank(gap.ExpectedBand)
		if errActual != nil || errExpected != nil || actual < expected {
			reports = append(reports, fmt.Sprintf("KNOWN GAP: scenario %q expected band %q or above, got %q: %s", gap.Scenario, gap.ExpectedBand, trace.Band, gap.Reason))
		}
	}
	return reports
}

// KnownGapList returns the known gaps list printed at the end of a replay.
func KnownGapList(g Golden) []string {
	traces := make(map[string]GoldenTrace, len(g.Traces))
	for _, trace := range g.Traces {
		traces[trace.Scenario] = trace
	}
	lines := make([]string, 0, len(g.KnownGaps))
	for _, gap := range g.KnownGaps {
		trace, ok := traces[gap.Scenario]
		actual := "<missing>"
		status := "still missing"
		if ok {
			actual = trace.Band
			rankActual, errActual := bandRank(trace.Band)
			rankExpected, errExpected := bandRank(gap.ExpectedBand)
			if errActual == nil && errExpected == nil && rankActual >= rankExpected {
				status = "meets expected; remove from known_gaps"
			}
		}
		lines = append(lines, fmt.Sprintf("known gap: scenario %q expected band %q or above, actual %q (%s): %s", gap.Scenario, gap.ExpectedBand, actual, status, gap.Reason))
	}
	return lines
}

// GateFailures returns one message for every real scenario that misses its
// expected band. Known-gap scenarios may miss their intended band without
// failing, but meeting it fails so the gap must be removed. All other real
// scenarios must not be in the ignore band.
func GateFailures(golden Golden) []string {
	if err := golden.ValidateKnownGaps(); err != nil {
		return []string{fmt.Sprintf("known gaps invalid: %v", err)}
	}
	known := knownGapMap(golden)
	failures := make([]string, 0)
	for _, trace := range golden.Traces {
		if trace.Label != LabelReal {
			continue
		}
		if gap, ok := known[trace.Scenario]; ok {
			actual, errActual := bandRank(trace.Band)
			expected, errExpected := bandRank(gap.ExpectedBand)
			if errActual != nil || errExpected != nil {
				failures = append(failures, fmt.Sprintf("scenario %q has an unknown band %q or expected band %q", trace.Scenario, trace.Band, gap.ExpectedBand))
				continue
			}
			if actual >= expected {
				failures = append(failures, fmt.Sprintf("known gap %q now meets expected band %q or above (got %q); remove from known_gaps", trace.Scenario, gap.ExpectedBand, trace.Band))
			}
			continue
		}
		if trace.Band == BandIgnore {
			failures = append(failures, fmt.Sprintf("scenario %q is real but in band %q", trace.Scenario, trace.Band))
		}
	}
	return failures
}

// CompareGolden reports every band or score input difference between the
// stored golden and the freshly computed one.
func CompareGolden(expected, actual Golden) []string {
	diffs := make([]string, 0)
	if len(expected.Traces) != len(actual.Traces) {
		return []string{fmt.Sprintf("trace count changed: expected %d, got %d", len(expected.Traces), len(actual.Traces))}
	}
	for i := range expected.Traces {
		want := expected.Traces[i]
		got := actual.Traces[i]
		prefix := fmt.Sprintf("trace %d scenario %q", i, got.Scenario)
		if want.Scenario != got.Scenario {
			diffs = append(diffs, fmt.Sprintf("%s: scenario changed from %q", prefix, want.Scenario))
		}
		if want.Label != got.Label {
			diffs = append(diffs, fmt.Sprintf("%s: label changed from %q to %q", prefix, want.Label, got.Label))
		}
		if want.Band != got.Band {
			diffs = append(diffs, fmt.Sprintf("%s: band changed from %q to %q", prefix, want.Band, got.Band))
		}
		if !closeEnough(want.Score, got.Score) {
			diffs = append(diffs, fmt.Sprintf("%s: score changed from %v to %v", prefix, want.Score, got.Score))
		}
		if !closeEnough(want.Confidence, got.Confidence) {
			diffs = append(diffs, fmt.Sprintf("%s: confidence changed from %v to %v", prefix, want.Confidence, got.Confidence))
		}
		if want.FloorApplied != got.FloorApplied {
			diffs = append(diffs, fmt.Sprintf("%s: floor_applied changed", prefix))
		}
		if !jsonEqual(want.Window, got.Window) {
			diffs = append(diffs, fmt.Sprintf("%s: window input changed", prefix))
		}
		if len(want.Families) != len(got.Families) {
			diffs = append(diffs, fmt.Sprintf("%s: family count changed", prefix))
			continue
		}
		for j := range want.Families {
			wantFamily := want.Families[j]
			gotFamily := got.Families[j]
			if wantFamily.ID != gotFamily.ID || !closeEnough(wantFamily.X, gotFamily.X) || !closeEnough(wantFamily.Score, gotFamily.Score) {
				diffs = append(diffs, fmt.Sprintf("%s: family %q score input changed", prefix, gotFamily.ID))
			}
			if len(wantFamily.Signals) != len(gotFamily.Signals) {
				diffs = append(diffs, fmt.Sprintf("%s: family %q signal count changed", prefix, gotFamily.ID))
				continue
			}
			for k := range wantFamily.Signals {
				if wantFamily.Signals[k].ID != gotFamily.Signals[k].ID ||
					!closeEnough(wantFamily.Signals[k].Idf, gotFamily.Signals[k].Idf) ||
					!closeEnough(wantFamily.Signals[k].Intensity, gotFamily.Signals[k].Intensity) {
					diffs = append(diffs, fmt.Sprintf("%s: family %q signal input changed", prefix, gotFamily.ID))
				}
			}
		}
		if !jsonEqual(want.Filters, got.Filters) {
			diffs = append(diffs, fmt.Sprintf("%s: filters changed", prefix))
		}
	}
	return diffs
}

func closeEnough(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return false
	}
	return math.Abs(a-b) <= 1e-9
}

func jsonEqual(a, b any) bool {
	first, errA := json.Marshal(a)
	second, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(first, second)
}
