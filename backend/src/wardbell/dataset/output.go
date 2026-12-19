package dataset

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"openward/src/wardbell"
)

// File names written by Write.
const (
	TrainFile    = "train.jsonl"
	ValFile      = "val.jsonl"
	TestFile     = "test.jsonl"
	ManifestFile = "manifest.json"
)

var bands = []string{wardbell.BandIgnore, wardbell.BandGrey, wardbell.BandSendDirect}

var peerRefPattern = regexp.MustCompile(`^p[1-9][0-9]*$`)

// CountRow is one non-zero cell of the family x variant x band table.
type CountRow struct {
	Family  string `json:"family"`
	Variant string `json:"variant"`
	Band    string `json:"band"`
	Count   int    `json:"count"`
}

// Manifest describes one generated dataset directory.
type Manifest struct {
	Synthetic        bool                `json:"synthetic"`
	Note             string              `json:"note"`
	Seed             int64               `json:"seed"`
	PerFamily        int                 `json:"per_family"`
	Split            map[string][]string `json:"split"`
	ExamplesPerSplit map[string]int      `json:"examples_per_split"`
	Counts           []CountRow          `json:"counts"`
	ReachingVerifier map[string]int      `json:"reaching_verifier"`
	Skipped          int                 `json:"skipped"`
}

// BuildManifest summarizes a generation result. Map keys are sorted by the JSON
// encoder and slices are in fixed order, so the output is deterministic.
func BuildManifest(result Result) Manifest {
	manifest := Manifest{
		Synthetic:        true,
		Note:             Note,
		Seed:             result.Seed,
		PerFamily:        result.PerFamily,
		Split:            make(map[string][]string, len(SplitNames())),
		ExamplesPerSplit: make(map[string]int, len(SplitNames())),
		ReachingVerifier: make(map[string]int, len(SplitNames())),
		Skipped:          result.Skipped,
	}
	for _, name := range SplitNames() {
		families := result.Split.Families(name)
		if families == nil {
			families = []string{}
		}
		manifest.Split[name] = families
		manifest.ExamplesPerSplit[name] = 0
		manifest.ReachingVerifier[name] = 0
	}
	cells := make(map[[3]string]int)
	for _, example := range result.Examples {
		cells[[3]string{example.Family, example.Variant, example.Band}]++
		manifest.ExamplesPerSplit[example.Split]++
		if example.ReachesVerifier {
			manifest.ReachingVerifier[example.Split]++
		}
	}
	manifest.Counts = make([]CountRow, 0, len(cells))
	for _, family := range FamilyNames() {
		for _, variant := range VariantNames() {
			for _, band := range bands {
				if count := cells[[3]string{family, variant, band}]; count > 0 {
					manifest.Counts = append(manifest.Counts, CountRow{Family: family, Variant: variant, Band: band, Count: count})
				}
			}
		}
	}
	return manifest
}

// EncodeExamples renders examples as JSON Lines.
func EncodeExamples(examples []Example) ([]byte, error) {
	var buffer bytes.Buffer
	for _, example := range examples {
		line, err := json.Marshal(example)
		if err != nil {
			return nil, fmt.Errorf("dataset: encode %s: %w", example.ID, err)
		}
		buffer.Write(line)
		buffer.WriteByte('\n')
	}
	return buffer.Bytes(), nil
}

// ReadExamples parses JSON Lines strictly: unknown fields and trailing data are
// rejected and every example must pass Validate.
func ReadExamples(reader io.Reader) ([]Example, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var examples []Example
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		var example Example
		if err := decoder.Decode(&example); err != nil {
			return nil, fmt.Errorf("dataset: example: %w", err)
		}
		if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
			return nil, errors.New("dataset: trailing data after example")
		}
		if err := example.Validate(); err != nil {
			return nil, err
		}
		examples = append(examples, example)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("dataset: read examples: %w", err)
	}
	return examples, nil
}

// Validate checks that an example only uses closed sets and numbers: a known
// family, variant, split and band, the constructed label and target of its
// family, a verifier target that the strict verifier parser accepts, and input
// identifiers taken from the scorer configuration and the closed zone list.
func (e Example) Validate() error {
	if !e.Synthetic {
		return fmt.Errorf("dataset: example %q is not marked synthetic", e.ID)
	}
	spec, ok := lookupFamily(e.Family)
	if !ok {
		return fmt.Errorf("dataset: example %q has unknown family %q", e.ID, e.Family)
	}
	if e.Label != spec.label {
		return fmt.Errorf("dataset: example %q label %q, want %q", e.ID, e.Label, spec.label)
	}
	validVariant := false
	for _, variant := range variantsFor(spec) {
		if e.Variant == variant {
			validVariant = true
		}
	}
	if !validVariant {
		return fmt.Errorf("dataset: example %q has variant %q not allowed for %s", e.ID, e.Variant, e.Family)
	}
	switch e.Split {
	case SplitTrain, SplitVal, SplitTest:
	default:
		return fmt.Errorf("dataset: example %q has unknown split %q", e.ID, e.Split)
	}
	if e.Target != spec.target {
		return fmt.Errorf("dataset: example %q target %+v, want %+v", e.ID, e.Target, spec.target)
	}
	raw, err := json.Marshal(struct {
		Decision   wardbell.VerifierDecision `json:"decision"`
		ReasonCode wardbell.ReasonCode       `json:"reason_code"`
		Confidence float64                   `json:"confidence"`
	}{e.Target.Decision, e.Target.ReasonCode, 1})
	if err != nil {
		return fmt.Errorf("dataset: example %q target: %w", e.ID, err)
	}
	if _, err := wardbell.ParseVerifierOutput(raw); err != nil {
		return fmt.Errorf("dataset: example %q target is outside the closed sets: %w", e.ID, err)
	}
	if e.Band != e.Input.Band {
		return fmt.Errorf("dataset: example %q band %q does not match input band %q", e.ID, e.Band, e.Input.Band)
	}
	if e.ReachesVerifier != (e.Band == wardbell.BandGrey) {
		return fmt.Errorf("dataset: example %q reaches_verifier does not match band %q", e.ID, e.Band)
	}
	return validateInput(e.ID, e.Input)
}

func validateInput(id string, input wardbell.VerifierInput) error {
	cfg, err := wardbell.DefaultConfig()
	if err != nil {
		return err
	}
	switch input.Band {
	case wardbell.BandIgnore, wardbell.BandGrey, wardbell.BandSendDirect:
	default:
		return fmt.Errorf("dataset: example %q has unknown band %q", id, input.Band)
	}
	for _, family := range input.Families {
		signals, ok := cfg.Families[family.ID]
		if !ok {
			return fmt.Errorf("dataset: example %q has unknown scorer family %q", id, family.ID)
		}
		known := make(map[string]bool, len(signals))
		for _, signal := range signals {
			known[signal] = true
		}
		for _, signal := range family.Signals {
			if !known[signal.ID] {
				return fmt.Errorf("dataset: example %q has signal %q outside family %q", id, signal.ID, family.ID)
			}
		}
	}
	zones := map[string]bool{"admin": true, "hidden_server": true, "shared_server": true, "employee": true, "gamer": true, "guest": true}
	for _, peer := range input.Peers {
		if !peerRefPattern.MatchString(peer.Ref) {
			return fmt.Errorf("dataset: example %q has peer ref %q", id, peer.Ref)
		}
		if !zones[peer.Zone] {
			return fmt.Errorf("dataset: example %q has zone %q", id, peer.Zone)
		}
		for _, family := range peer.Families {
			if _, ok := cfg.Families[family]; !ok {
				return fmt.Errorf("dataset: example %q has peer family %q", id, family)
			}
		}
	}
	for _, zone := range input.Zones {
		if !zones[zone] {
			return fmt.Errorf("dataset: example %q has zone %q", id, zone)
		}
	}
	for _, filter := range input.FilterIDs {
		if filter != wardbell.FilterMaintenanceWindow && filter != wardbell.FilterSleepingLaptops {
			return fmt.Errorf("dataset: example %q has filter %q", id, filter)
		}
	}
	return nil
}

// ExamplesForSplit returns the examples of one split in generation order.
func (r Result) ExamplesForSplit(split string) []Example {
	var out []Example
	for _, example := range r.Examples {
		if example.Split == split {
			out = append(out, example)
		}
	}
	return out
}

// Write creates dir if needed and writes train.jsonl, val.jsonl, test.jsonl and
// manifest.json. It refuses to write when any of the four files already exists,
// so a dataset is never overwritten or mixed with an earlier run.
func Write(dir string, result Result) error {
	files := []string{TrainFile, ValFile, TestFile, ManifestFile}
	for _, name := range files {
		_, err := os.Stat(filepath.Join(dir, name))
		if err == nil {
			return fmt.Errorf("dataset: %s already exists in %s", name, dir)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("dataset: check %s: %w", name, err)
		}
	}
	contents := make(map[string][]byte, len(files))
	for split, name := range map[string]string{SplitTrain: TrainFile, SplitVal: ValFile, SplitTest: TestFile} {
		encoded, err := EncodeExamples(result.ExamplesForSplit(split))
		if err != nil {
			return err
		}
		contents[name] = encoded
	}
	manifest, err := json.MarshalIndent(BuildManifest(result), "", "  ")
	if err != nil {
		return fmt.Errorf("dataset: encode manifest: %w", err)
	}
	contents[ManifestFile] = append(manifest, '\n')

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("dataset: create %s: %w", dir, err)
	}
	for _, name := range files {
		if err := writeNew(filepath.Join(dir, name), contents[name]); err != nil {
			return err
		}
	}
	return nil
}

func writeNew(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("dataset: create %s: %w", path, err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("dataset: write %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("dataset: close %s: %w", path, err)
	}
	return nil
}

// FormatBandTable renders the family x band table, the number of examples that
// reach the verifier per split and the skipped count. Real families whose
// examples all land in ignore are visible here as known gaps of the
// placeholder weights; the table is a report, not a tuning target.
func FormatBandTable(result Result) string {
	cells := make(map[[2]string]int)
	totals := make(map[string]int)
	for _, example := range result.Examples {
		cells[[2]string{example.Family, example.Band}]++
		totals[example.Family]++
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%-29s %-6s %-5s %7s %7s %11s %7s\n", "family", "label", "split", wardbell.BandIgnore, wardbell.BandGrey, wardbell.BandSendDirect, "total")
	for _, family := range FamilyNames() {
		spec, _ := lookupFamily(family)
		splitName, _ := result.Split.Of(family)
		fmt.Fprintf(&out, "%-29s %-6s %-5s %7d %7d %11d %7d\n", family, spec.label, splitName,
			cells[[2]string{family, wardbell.BandIgnore}], cells[[2]string{family, wardbell.BandGrey}],
			cells[[2]string{family, wardbell.BandSendDirect}], totals[family])
	}
	manifest := BuildManifest(result)
	out.WriteString("\nreaching the verifier (band grey):")
	for _, name := range SplitNames() {
		fmt.Fprintf(&out, " %s=%d/%d", name, manifest.ReachingVerifier[name], manifest.ExamplesPerSplit[name])
	}
	fmt.Fprintf(&out, "\nskipped windows: %d\n", result.Skipped)
	fmt.Fprintf(&out, "synthetic: %s\n", Note)
	return out.String()
}
