package dataset

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"openward/src/wardbell"
)

func generate(t *testing.T, seed int64, perFamily int) Result {
	t.Helper()
	result, err := GenerateWithSplit(seed, perFamily, DefaultSplit())
	if err != nil {
		t.Fatalf("GenerateWithSplit: %v", err)
	}
	return result
}

func writeDir(t *testing.T, seed int64, perFamily int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "out")
	if err := Write(dir, generate(t, seed, perFamily)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	return dir
}

func readFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

func TestSameSeedGivesIdenticalFiles(t *testing.T) {
	first := writeDir(t, 42, 30)
	second := writeDir(t, 42, 30)
	other := writeDir(t, 43, 30)
	differs := false
	for _, name := range []string{TrainFile, ValFile, TestFile, ManifestFile} {
		a, b := readFile(t, first, name), readFile(t, second, name)
		if len(a) == 0 {
			t.Fatalf("%s is empty", name)
		}
		if !bytes.Equal(a, b) {
			t.Fatalf("%s differs between two runs with the same seed", name)
		}
		if name != ManifestFile && !bytes.Equal(a, readFile(t, other, name)) {
			differs = true
		}
	}
	if !differs {
		t.Fatal("a different seed produced identical example files")
	}
	if bytes.Equal(readFile(t, first, ManifestFile), readFile(t, other, ManifestFile)) {
		t.Fatal("manifest does not record the seed")
	}
}

func TestGenerateWrapperMatchesDefaultSplit(t *testing.T) {
	examples, err := Generate(5, 12)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(examples, generate(t, 5, 12).Examples) {
		t.Fatal("Generate differs from GenerateWithSplit with the default split")
	}
}

func TestNoFamilyInTwoSplitsAndEverySplitHasBothLabels(t *testing.T) {
	result := generate(t, 1, 20)
	familySplit := map[string]string{}
	splitLabels := map[string]map[string]bool{}
	for _, example := range result.Examples {
		if previous, ok := familySplit[example.Family]; ok && previous != example.Split {
			t.Fatalf("family %s is in %s and %s", example.Family, previous, example.Split)
		}
		familySplit[example.Family] = example.Split
		if splitLabels[example.Split] == nil {
			splitLabels[example.Split] = map[string]bool{}
		}
		splitLabels[example.Split][example.Label] = true
	}
	if len(familySplit) != len(FamilyNames()) {
		t.Fatalf("families present = %d, want %d", len(familySplit), len(FamilyNames()))
	}
	for _, split := range SplitNames() {
		if !splitLabels[split][wardbell.LabelReal] || !splitLabels[split][wardbell.LabelBenign] {
			t.Fatalf("split %s labels = %v, want real and benign", split, splitLabels[split])
		}
	}
	want := map[string]string{
		"stolen_key_new_endpoint":     SplitTest,
		"self_healing_blip":           SplitTest,
		"port_scan_guest_or_employee": SplitVal,
		"planned_maintenance":         SplitVal,
		"server_pings_user":           SplitTrain,
		"tunnel_or_service_down":      SplitTrain,
		"large_legitimate_download":   SplitTrain,
		"laptop_sleep":                SplitTrain,
	}
	if !reflect.DeepEqual(familySplit, want) {
		t.Fatalf("default split = %v, want %v", familySplit, want)
	}
}

func TestSplitValidation(t *testing.T) {
	valid := DefaultSplit()
	if err := valid.Validate(); err != nil {
		t.Fatalf("default split rejected: %v", err)
	}
	clone := func() Split {
		return Split{
			Train: append([]string(nil), valid.Train...),
			Val:   append([]string(nil), valid.Val...),
			Test:  append([]string(nil), valid.Test...),
		}
	}
	cases := []struct {
		name   string
		mutate func(*Split)
		want   string
	}{
		{"family in two sets", func(s *Split) { s.Val = append(s.Val, "laptop_sleep") }, "both train and val"},
		{"family twice in one set", func(s *Split) { s.Test = append(s.Test, "self_healing_blip") }, "twice in test"},
		{"unknown family", func(s *Split) { s.Test = append(s.Test, "made_up") }, "unknown family"},
		{"unassigned family", func(s *Split) { s.Train = s.Train[1:] }, "not assigned"},
		{"no real family", func(s *Split) {
			s.Val = []string{"planned_maintenance", "laptop_sleep"}
			s.Train = []string{"server_pings_user", "tunnel_or_service_down", "large_legitimate_download", "port_scan_guest_or_employee"}
		}, "no real family"},
		{"no benign family", func(s *Split) {
			s.Test = []string{"stolen_key_new_endpoint", "port_scan_guest_or_employee"}
			s.Val = []string{"server_pings_user", "planned_maintenance", "self_healing_blip"}
			s.Train = []string{"tunnel_or_service_down", "large_legitimate_download", "laptop_sleep"}
		}, "no benign family"},
		{"empty set", func(s *Split) {
			s.Train = append(s.Train, s.Test...)
			s.Test = nil
		}, "split test has no real family"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			split := clone()
			tc.mutate(&split)
			err := split.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.want)
			}
			if _, genErr := GenerateWithSplit(1, 4, split); genErr == nil {
				t.Fatal("GenerateWithSplit accepted an invalid split")
			}
		})
	}
}

func TestCustomSplitIsHonored(t *testing.T) {
	split := Split{
		Train: []string{"stolen_key_new_endpoint", "self_healing_blip", "laptop_sleep"},
		Val:   []string{"server_pings_user", "planned_maintenance"},
		Test:  []string{"port_scan_guest_or_employee", "tunnel_or_service_down", "large_legitimate_download"},
	}
	result, err := GenerateWithSplit(3, 8, split)
	if err != nil {
		t.Fatal(err)
	}
	for _, example := range result.Examples {
		want, _ := split.Of(example.Family)
		if example.Split != want {
			t.Fatalf("%s split = %s, want %s", example.Family, example.Split, want)
		}
	}
}

func TestParseFamilyList(t *testing.T) {
	list, err := ParseFamilyList(" a , b,c ")
	if err != nil || !reflect.DeepEqual(list, []string{"a", "b", "c"}) {
		t.Fatalf("ParseFamilyList = %v, %v", list, err)
	}
	if list, err := ParseFamilyList(""); err != nil || list != nil {
		t.Fatalf("empty list = %v, %v", list, err)
	}
	if _, err := ParseFamilyList("a,,b"); err == nil {
		t.Fatal("empty item accepted")
	}
}

func TestEveryExampleUsesClosedSetsOnly(t *testing.T) {
	result := generate(t, 9, 40)
	for _, example := range result.Examples {
		if err := example.Validate(); err != nil {
			t.Fatalf("%s: %v", example.ID, err)
		}
	}

	// Walk the JSON of every input: all strings must come from closed sets.
	cfg, err := wardbell.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	closed := map[string]bool{
		"admin": true, "hidden_server": true, "shared_server": true, "employee": true, "gamer": true, "guest": true,
		wardbell.BandIgnore: true, wardbell.BandGrey: true, wardbell.BandSendDirect: true,
		wardbell.FilterMaintenanceWindow: true, wardbell.FilterSleepingLaptops: true,
	}
	for family, signals := range cfg.Families {
		closed[family] = true
		for _, signal := range signals {
			closed[signal] = true
		}
	}
	for _, example := range result.Examples {
		raw, err := json.Marshal(example.Input)
		if err != nil {
			t.Fatal(err)
		}
		var generic any
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatal(err)
		}
		var walk func(value any)
		walk = func(value any) {
			switch v := value.(type) {
			case string:
				if !closed[v] && !peerRefPattern.MatchString(v) {
					t.Fatalf("%s: input has free text %q", example.ID, v)
				}
			case []any:
				for _, item := range v {
					walk(item)
				}
			case map[string]any:
				for _, item := range v {
					walk(item)
				}
			}
		}
		walk(generic)
	}

	// Confidence is not part of the target.
	raw, err := json.Marshal(result.Examples[0])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	var target map[string]any
	if err := json.Unmarshal(fields["target"], &target); err != nil {
		t.Fatal(err)
	}
	if len(target) != 2 || target["decision"] == nil || target["reason_code"] == nil {
		t.Fatalf("target = %v, want only decision and reason_code", target)
	}
}

func TestValidateRejectsTamperedExamples(t *testing.T) {
	good := generate(t, 1, 4).Examples[0]
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Example){
		"not synthetic":    func(e *Example) { e.Synthetic = false },
		"unknown family":   func(e *Example) { e.Family = "made_up" },
		"wrong label":      func(e *Example) { e.Label = wardbell.LabelBenign },
		"wrong variant":    func(e *Example) { e.Variant = VariantBenignHighIntensity },
		"unknown split":    func(e *Example) { e.Split = "dev" },
		"wrong decision":   func(e *Example) { e.Target.Decision = wardbell.VerifierSuppress },
		"open reason code": func(e *Example) { e.Target.ReasonCode = "because" },
		"band mismatch":    func(e *Example) { e.Band = wardbell.BandIgnore },
		"verifier flag":    func(e *Example) { e.ReachesVerifier = true },
		"unknown signal": func(e *Example) {
			e.Input.Families[0].Signals = append(e.Input.Families[0].Signals, wardbell.VerifierSignal{ID: "free text"})
		},
		"free text zone":     func(e *Example) { e.Input.Peers[0].Zone = "10.200.200.5" },
		"free text peer ref": func(e *Example) { e.Input.Peers[0].Ref = "alice-laptop" },
		"unknown filter":     func(e *Example) { e.Input.FilterIDs = []string{"manual"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			copyOf := good
			var raw []byte
			raw, err := json.Marshal(good)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &copyOf); err != nil {
				t.Fatal(err)
			}
			mutate(&copyOf)
			if err := copyOf.Validate(); err == nil {
				t.Fatal("Validate() accepted a tampered example")
			}
		})
	}
}

func TestEveryRecordIsSyntheticAndManifestSaysSo(t *testing.T) {
	dir := writeDir(t, 2, 12)
	for _, name := range []string{TrainFile, ValFile, TestFile} {
		data := readFile(t, dir, name)
		for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(line, &fields); err != nil {
				t.Fatal(err)
			}
			if string(fields["synthetic"]) != "true" {
				t.Fatalf("%s has a record without synthetic=true: %s", name, line)
			}
		}
		examples, err := ReadExamples(bytes.NewReader(data))
		if err != nil || len(examples) == 0 {
			t.Fatalf("ReadExamples(%s) = %d examples, %v", name, len(examples), err)
		}
	}
	var manifest Manifest
	if err := json.Unmarshal(readFile(t, dir, ManifestFile), &manifest); err != nil {
		t.Fatal(err)
	}
	if !manifest.Synthetic || manifest.Note != Note || !strings.Contains(manifest.Note, "not measurements") {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Seed != 2 || manifest.PerFamily != 12 {
		t.Fatalf("manifest seed/per_family = %d/%d", manifest.Seed, manifest.PerFamily)
	}
	if !reflect.DeepEqual(manifest.Split[SplitTest], []string{"stolen_key_new_endpoint", "self_healing_blip"}) {
		t.Fatalf("manifest test split = %v", manifest.Split[SplitTest])
	}
}

func TestManifestCountsMatchExamples(t *testing.T) {
	result := generate(t, 6, 24)
	manifest := BuildManifest(result)
	total := 0
	for _, row := range manifest.Counts {
		total += row.Count
	}
	if total != len(result.Examples) {
		t.Fatalf("manifest counts sum = %d, want %d", total, len(result.Examples))
	}
	splitTotal, reaching := 0, 0
	for _, split := range SplitNames() {
		splitTotal += manifest.ExamplesPerSplit[split]
		reaching += manifest.ReachingVerifier[split]
	}
	grey := 0
	for _, example := range result.Examples {
		if example.Band == wardbell.BandGrey {
			grey++
		}
	}
	if splitTotal != len(result.Examples) || reaching != grey {
		t.Fatalf("split total %d / reaching %d, want %d / %d", splitTotal, reaching, len(result.Examples), grey)
	}
}

func TestVariants(t *testing.T) {
	result := generate(t, 11, 40)
	maintenanceReal := map[string]int{}
	for _, example := range result.Examples {
		switch example.Variant {
		case VariantBase:
		case VariantRealDuringMaintenance:
			if example.Label != wardbell.LabelReal {
				t.Fatalf("%s: real_during_maintenance on a %s family", example.ID, example.Label)
			}
			if !example.Input.MaintenanceWindow {
				t.Fatalf("%s: maintenance_window is false", example.ID)
			}
			maintenanceReal[example.Family]++
		case VariantBenignHighIntensity:
			if example.Label != wardbell.LabelBenign {
				t.Fatalf("%s: benign_high_intensity on a %s family", example.ID, example.Label)
			}
		default:
			t.Fatalf("%s: unknown variant %q", example.ID, example.Variant)
		}
		if example.Variant == VariantBase && example.Label == wardbell.LabelReal && example.Family != "planned_maintenance" && example.Input.MaintenanceWindow {
			t.Fatalf("%s: base real example is inside a maintenance window", example.ID)
		}
	}
	for _, family := range FamilyNames() {
		label, _ := LabelFor(family)
		if label == wardbell.LabelReal && maintenanceReal[family] == 0 {
			t.Fatalf("no real_during_maintenance example for %s", family)
		}
	}
	// 40 per family: 10 variant examples and 30 base examples each.
	counts := map[[2]string]int{}
	for _, example := range result.Examples {
		counts[[2]string{example.Family, example.Variant}]++
	}
	for _, family := range FamilyNames() {
		label, _ := LabelFor(family)
		variant := VariantBenignHighIntensity
		if label == wardbell.LabelReal {
			variant = VariantRealDuringMaintenance
		}
		if counts[[2]string{family, VariantBase}] != 30 || counts[[2]string{family, variant}] != 10 {
			t.Fatalf("%s counts = base %d, %s %d", family, counts[[2]string{family, VariantBase}], variant, counts[[2]string{family, variant}])
		}
	}
}

func TestMaintenanceDoesNotSilenceIsolationBreach(t *testing.T) {
	for _, example := range generate(t, 4, 20).Examples {
		if example.Family == "server_pings_user" && example.Variant == VariantRealDuringMaintenance && example.Band != wardbell.BandSendDirect {
			t.Fatalf("%s: isolation breach inside maintenance scored %s", example.ID, example.Band)
		}
	}
}

func TestSmallPerFamilyStillHasEveryVariant(t *testing.T) {
	result := generate(t, 1, minPerFamily)
	for _, family := range FamilyNames() {
		variants := map[string]int{}
		for _, example := range result.Examples {
			if example.Family == family {
				variants[example.Variant]++
			}
		}
		if len(variants) != 2 || variants[VariantBase] != 1 {
			t.Fatalf("%s variants = %v, want one base and one variant example", family, variants)
		}
	}
	if _, err := GenerateWithSplit(1, minPerFamily-1, DefaultSplit()); err == nil {
		t.Fatal("per-family below the minimum was accepted")
	}
}

func TestIntensityRangesOverlapBetweenLabels(t *testing.T) {
	result := generate(t, 1, 200)
	type span struct{ low, high float64 }
	spans := map[string]*span{}
	scores := map[string]*span{}
	update := func(m map[string]*span, key string, value float64) {
		s := m[key]
		if s == nil {
			m[key] = &span{value, value}
			return
		}
		if value < s.low {
			s.low = value
		}
		if value > s.high {
			s.high = value
		}
	}
	for _, example := range result.Examples {
		highest := 0.0
		for _, family := range example.Input.Families {
			for _, signal := range family.Signals {
				if signal.Intensity > highest {
					highest = signal.Intensity
				}
			}
		}
		if highest > 0 {
			update(spans, example.Label, highest)
		}
		update(scores, example.Label, example.Input.Score)
	}
	real, benign := spans[wardbell.LabelReal], spans[wardbell.LabelBenign]
	if real == nil || benign == nil {
		t.Fatal("missing a label")
	}
	if real.low > benign.high || benign.low > real.high {
		t.Fatalf("non-zero max intensity ranges do not overlap: real %+v benign %+v", *real, *benign)
	}
	realScore, benignScore := scores[wardbell.LabelReal], scores[wardbell.LabelBenign]
	if realScore.low > benignScore.high || benignScore.low > realScore.high {
		t.Fatalf("score ranges do not overlap: real %+v benign %+v", *realScore, *benignScore)
	}
}

func TestSkippedWindowsAreCounted(t *testing.T) {
	original := score
	t.Cleanup(func() { score = original })
	calls := 0
	score = func(window wardbell.Window) (wardbell.Output, error) {
		calls++
		if calls%5 == 0 {
			return wardbell.Output{}, errors.New("rejected")
		}
		return original(window)
	}
	result := generate(t, 1, 10)
	total := len(FamilyNames()) * 10
	if result.Skipped != total/5 {
		t.Fatalf("skipped = %d, want %d", result.Skipped, total/5)
	}
	if len(result.Examples)+result.Skipped != total {
		t.Fatalf("examples %d + skipped %d != %d", len(result.Examples), result.Skipped, total)
	}
	if BuildManifest(result).Skipped != result.Skipped {
		t.Fatal("manifest does not carry the skipped count")
	}

	score = func(wardbell.Window) (wardbell.Output, error) { return wardbell.Output{}, errors.New("rejected") }
	if _, err := GenerateWithSplit(1, 4, DefaultSplit()); err == nil {
		t.Fatal("a run where every window is rejected must fail")
	}
}

func TestTargetMapping(t *testing.T) {
	table := []struct {
		family   string
		label    string
		decision wardbell.VerifierDecision
		reason   wardbell.ReasonCode
	}{
		{"server_pings_user", wardbell.LabelReal, wardbell.VerifierNotify, wardbell.ReasonUnknown},
		{"port_scan_guest_or_employee", wardbell.LabelReal, wardbell.VerifierNotify, wardbell.ReasonScanPattern},
		{"stolen_key_new_endpoint", wardbell.LabelReal, wardbell.VerifierEscalate, wardbell.ReasonKeyCompromise},
		{"tunnel_or_service_down", wardbell.LabelReal, wardbell.VerifierNotify, wardbell.ReasonServiceFailure},
		{"large_legitimate_download", wardbell.LabelBenign, wardbell.VerifierSuppress, wardbell.ReasonBenignTransfer},
		{"laptop_sleep", wardbell.LabelBenign, wardbell.VerifierSuppress, wardbell.ReasonLaptopSleep},
		{"self_healing_blip", wardbell.LabelBenign, wardbell.VerifierSuppress, wardbell.ReasonTransientBlip},
		{"planned_maintenance", wardbell.LabelBenign, wardbell.VerifierSuppress, wardbell.ReasonKnownBackupWindow},
	}
	if len(table) != len(FamilyNames()) {
		t.Fatalf("table has %d rows, generator has %d families", len(table), len(FamilyNames()))
	}
	for _, row := range table {
		t.Run(row.family, func(t *testing.T) {
			target, ok := TargetFor(row.family)
			if !ok || target.Decision != row.decision || target.ReasonCode != row.reason {
				t.Fatalf("TargetFor = %+v, %v; want %s / %s", target, ok, row.decision, row.reason)
			}
			label, _ := LabelFor(row.family)
			if label != row.label {
				t.Fatalf("label = %s, want %s", label, row.label)
			}
			// Suppress targets are exactly the benign families.
			if (target.Decision == wardbell.VerifierSuppress) != (label == wardbell.LabelBenign) {
				t.Fatalf("%s: decision %s does not follow label %s", row.family, target.Decision, label)
			}
		})
	}
	if _, ok := TargetFor("made_up"); ok {
		t.Fatal("TargetFor accepted an unknown family")
	}
}

func TestFamiliesMatchWardbellScenarios(t *testing.T) {
	if !reflect.DeepEqual(FamilyNames(), wardbell.ScenarioNames()) {
		t.Fatalf("families = %v, want %v", FamilyNames(), wardbell.ScenarioNames())
	}
	for _, family := range FamilyNames() {
		label, _ := LabelFor(family)
		trace := wardbell.Trace{Synthetic: true, Scenario: family, Label: label}
		if err := trace.Validate(); err != nil {
			t.Fatalf("label of %s disagrees with the scorer's scenario labels: %v", family, err)
		}
	}
}

func TestWriteRefusesExistingDataset(t *testing.T) {
	dir := writeDir(t, 1, 4)
	before := readFile(t, dir, TrainFile)
	if err := Write(dir, generate(t, 2, 4)); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("Write over an existing dataset = %v", err)
	}
	if !bytes.Equal(before, readFile(t, dir, TrainFile)) {
		t.Fatal("existing train.jsonl was modified")
	}
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, TrainFile), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(empty, generate(t, 1, 4)); err == nil {
		t.Fatal("Write accepted a directory that already contains train.jsonl")
	}
}

func TestReadExamplesRejectsBadLines(t *testing.T) {
	good := generate(t, 1, 4).Examples[0]
	line, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"unknown field": strings.Replace(string(line), `"synthetic":true`, `"synthetic":true,"extra":1`, 1),
		"trailing data": string(line) + " {}",
		"not json":      "nope",
		"not synthetic": strings.Replace(string(line), `"synthetic":true`, `"synthetic":false`, 1),
	} {
		if _, err := ReadExamples(strings.NewReader(data)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestFormatBandTable(t *testing.T) {
	text := FormatBandTable(generate(t, 1, 8))
	for _, family := range FamilyNames() {
		if !strings.Contains(text, family) {
			t.Fatalf("table is missing %s:\n%s", family, text)
		}
	}
	for _, want := range []string{"ignore", "grey", "send_direct", "reaching the verifier", "skipped windows: 0", Note} {
		if !strings.Contains(text, want) {
			t.Fatalf("table is missing %q:\n%s", want, text)
		}
	}
}
