// Package dataset generates labeled synthetic verifier examples from the
// deterministic Wardbell scorer. Every record is marked synthetic and its label
// and target are constructed from the scenario family, not measured. The
// output must never be used to claim real detection accuracy.
package dataset

import (
	"errors"
	"fmt"
	"math"
	"math/rand"

	"openward/src/wardbell"
)

// Note is written to the manifest and printed by the command.
const Note = "constructed labels, not measurements; do not use to claim real accuracy"

// Variants of one family. All variants of a family stay in the same split.
const (
	VariantBase                  = "base"
	VariantRealDuringMaintenance = "real_during_maintenance"
	VariantBenignHighIntensity   = "benign_high_intensity"
)

// Value factor ranges. The factor scales every base signal value of an example.
const (
	factorMin         = 0.3
	factorMax         = 3.0
	highFactorMin     = 2.0
	highFactorMax     = 3.0
	durationMinSecond = 120
	durationMaxSecond = 400
	samplesMin        = 4
	samplesMax        = 20
	peersMin          = 1
	peersMax          = 3
	windowMinutes     = 5
	baselineWindows   = 99
)

// minPerFamily is the smallest per-family count: one base example and one
// variant example.
const minPerFamily = 2

// Target is the constructed verifier answer. Confidence is deliberately absent.
type Target struct {
	Decision   wardbell.VerifierDecision `json:"decision"`
	ReasonCode wardbell.ReasonCode       `json:"reason_code"`
}

// Example is one synthetic verifier example, written as one JSON line.
type Example struct {
	ID              string                 `json:"id"`
	Synthetic       bool                   `json:"synthetic"`
	Family          string                 `json:"family"`
	Variant         string                 `json:"variant"`
	Label           string                 `json:"label"`
	Split           string                 `json:"split"`
	Band            string                 `json:"band"`
	ReachesVerifier bool                   `json:"reaches_verifier"`
	Input           wardbell.VerifierInput `json:"input"`
	Target          Target                 `json:"target"`
}

// Result is the output of one generation run.
type Result struct {
	Seed      int64
	PerFamily int
	Split     Split
	Examples  []Example
	// Skipped counts windows the scorer rejected. They are not in Examples.
	Skipped int
}

type signalSpec struct {
	id   string
	base float64
}

// branch is one shape of a family. Most families have one branch; the port scan
// family has a guest branch and an employee branch.
type branch struct {
	signals []signalSpec
	// zones is the fixed zone list for the peer refs. An example with n peers
	// uses the first n entries.
	zones [peersMax]string
}

type familySpec struct {
	name   string
	label  string
	target Target
	// branches has at least one entry; an example picks one at random when
	// there is more than one.
	branches []branch
	// peerFamilies are the scorer families that each get n peers involved.
	peerFamilies []string
	// sleepingFamilies are the identity or availability families in which every
	// involved peer is a sleeping laptop.
	sleepingFamilies []string
	// maintenance is true when the family is always inside a maintenance window.
	maintenance bool
}

const (
	rxBase = 1500000
	txBase = 500000
)

var serverZones = [peersMax]string{"hidden_server", "shared_server", "hidden_server"}

// families is in the scenario order of the Wardbell design document. The
// signals, peer counts and context reproduce the synthetic trace generator used
// by the replay test, with the variation ranges of this package applied on top.
var families = []familySpec{
	{
		name:   "server_pings_user",
		label:  wardbell.LabelReal,
		target: Target{Decision: wardbell.VerifierNotify, ReasonCode: wardbell.ReasonUnknown},
		branches: []branch{{
			signals: []signalSpec{{"mirror_drop_server_to_admin", 5}, {"mirror_drop_server_to_humans", 2.5}},
			zones:   serverZones,
		}},
		peerFamilies: []string{"isolation_breach"},
	},
	{
		name:   "port_scan_guest_or_employee",
		label:  wardbell.LabelReal,
		target: Target{Decision: wardbell.VerifierNotify, ReasonCode: wardbell.ReasonScanPattern},
		branches: []branch{
			{
				signals: []signalSpec{{"lateral_drop_guest_to_all", 20}},
				zones:   [peersMax]string{"guest", "guest", "guest"},
			},
			{
				signals: []signalSpec{{"lateral_drop_employee_to_servers", 20}, {"lateral_drop_employee_to_humans", 10}},
				zones:   [peersMax]string{"employee", "employee", "employee"},
			},
		},
		peerFamilies: []string{"lateral"},
	},
	{
		name:   "stolen_key_new_endpoint",
		label:  wardbell.LabelReal,
		target: Target{Decision: wardbell.VerifierEscalate, ReasonCode: wardbell.ReasonKeyCompromise},
		branches: []branch{{
			signals: []signalSpec{{"endpoint_changes", 4}, {"new_endpoint", 1}, {"rx_spike", rxBase}, {"tx_spike", txBase}},
			zones:   [peersMax]string{"employee", "admin", "gamer"},
		}},
		peerFamilies: []string{"identity", "data_movement"},
	},
	{
		name:   "tunnel_or_service_down",
		label:  wardbell.LabelReal,
		target: Target{Decision: wardbell.VerifierNotify, ReasonCode: wardbell.ReasonServiceFailure},
		branches: []branch{{
			signals: []signalSpec{{"service_down", 1}, {"always_on_silent", 1}},
			zones:   [peersMax]string{"shared_server", "hidden_server", "shared_server"},
		}},
		peerFamilies: []string{"availability"},
	},
	{
		name:   "large_legitimate_download",
		label:  wardbell.LabelBenign,
		target: Target{Decision: wardbell.VerifierSuppress, ReasonCode: wardbell.ReasonBenignTransfer},
		branches: []branch{{
			signals: []signalSpec{{"rx_spike", rxBase}, {"tx_spike", txBase}},
			zones:   [peersMax]string{"employee", "admin", "employee"},
		}},
		peerFamilies: []string{"data_movement"},
	},
	{
		name:   "laptop_sleep",
		label:  wardbell.LabelBenign,
		target: Target{Decision: wardbell.VerifierSuppress, ReasonCode: wardbell.ReasonLaptopSleep},
		branches: []branch{{
			signals: []signalSpec{{"endpoint_changes", 2}, {"always_on_silent", 1}},
			zones:   [peersMax]string{"employee", "employee", "gamer"},
		}},
		peerFamilies:     []string{"identity", "availability"},
		sleepingFamilies: []string{"identity", "availability"},
	},
	{
		name:   "self_healing_blip",
		label:  wardbell.LabelBenign,
		target: Target{Decision: wardbell.VerifierSuppress, ReasonCode: wardbell.ReasonTransientBlip},
		branches: []branch{{
			signals: []signalSpec{{"load_high", 6}, {"disk_used_high", 0.2}},
			zones:   serverZones,
		}},
		peerFamilies: []string{"host_stress"},
	},
	{
		name:   "planned_maintenance",
		label:  wardbell.LabelBenign,
		target: Target{Decision: wardbell.VerifierSuppress, ReasonCode: wardbell.ReasonKnownBackupWindow},
		branches: []branch{{
			signals: []signalSpec{{"service_down", 1}, {"endpoint_changes", 2}, {"lateral_drop_guest_to_all", 20}, {"rx_spike", rxBase}},
			zones:   [peersMax]string{"shared_server", "admin", "hidden_server"},
		}},
		peerFamilies: []string{"availability", "identity", "lateral", "data_movement"},
		maintenance:  true,
	},
}

// FamilyNames returns the scenario family names in generation order.
func FamilyNames() []string {
	names := make([]string, 0, len(families))
	for _, family := range families {
		names = append(names, family.name)
	}
	return names
}

// LabelFor returns the constructed label of a family.
func LabelFor(family string) (string, bool) {
	spec, ok := lookupFamily(family)
	if !ok {
		return "", false
	}
	return spec.label, true
}

// TargetFor returns the constructed verifier target of a family.
func TargetFor(family string) (Target, bool) {
	spec, ok := lookupFamily(family)
	if !ok {
		return Target{}, false
	}
	return spec.target, true
}

func lookupFamily(name string) (familySpec, bool) {
	for _, family := range families {
		if family.name == name {
			return family, true
		}
	}
	return familySpec{}, false
}

// variantsFor lists the variants of a family in generation order.
func variantsFor(spec familySpec) []string {
	if spec.label == wardbell.LabelReal {
		return []string{VariantBase, VariantRealDuringMaintenance}
	}
	return []string{VariantBase, VariantBenignHighIntensity}
}

// VariantNames returns every variant name in a fixed order.
func VariantNames() []string {
	return []string{VariantBase, VariantRealDuringMaintenance, VariantBenignHighIntensity}
}

// score is replaceable in tests to exercise the skip path.
var score = wardbell.Score

// Generate returns perFamily examples for every family using the default
// split. The same seed and perFamily always produce the same examples.
func Generate(seed int64, perFamily int) ([]Example, error) {
	result, err := GenerateWithSplit(seed, perFamily, DefaultSplit())
	if err != nil {
		return nil, err
	}
	return result.Examples, nil
}

// GenerateWithSplit is Generate with an explicit split. It also reports how
// many windows the scorer rejected.
func GenerateWithSplit(seed int64, perFamily int, split Split) (Result, error) {
	if perFamily < minPerFamily {
		return Result{}, fmt.Errorf("dataset: per-family count %d is below the minimum %d", perFamily, minPerFamily)
	}
	if err := split.Validate(); err != nil {
		return Result{}, err
	}
	rng := rand.New(rand.NewSource(seed))
	result := Result{Seed: seed, PerFamily: perFamily, Split: split}

	variantCount := perFamily / 4
	if variantCount < 1 {
		variantCount = 1
	}
	baseCount := perFamily - variantCount

	for _, spec := range families {
		splitName, ok := split.Of(spec.name)
		if !ok {
			return Result{}, fmt.Errorf("dataset: family %q has no split", spec.name)
		}
		for _, variant := range variantsFor(spec) {
			count := variantCount
			if variant == VariantBase {
				count = baseCount
			}
			for i := 0; i < count; i++ {
				window, peerZones := buildWindow(rng, spec, variant)
				output, err := score(window)
				if err != nil {
					result.Skipped++
					continue
				}
				input, err := wardbell.BuildVerifierInput(window, output, peerZones)
				if err != nil {
					return Result{}, fmt.Errorf("dataset: %s %s %d: %w", spec.name, variant, i, err)
				}
				result.Examples = append(result.Examples, Example{
					ID:              fmt.Sprintf("%s-%s-%04d", spec.name, variant, i),
					Synthetic:       true,
					Family:          spec.name,
					Variant:         variant,
					Label:           spec.label,
					Split:           splitName,
					Band:            output.Band,
					ReachesVerifier: output.Band == wardbell.BandGrey,
					Input:           input,
					Target:          spec.target,
				})
			}
		}
	}
	if len(result.Examples) == 0 {
		return Result{}, errors.New("dataset: the scorer rejected every window")
	}
	return result, nil
}

// buildWindow draws one example. The draw order is fixed: factor, duration,
// samples, hour, weekday, peers, then the branch when the family has several.
func buildWindow(rng *rand.Rand, spec familySpec, variant string) (wardbell.Window, []string) {
	factor := logUniform(rng, factorMin, factorMax)
	if variant == VariantBenignHighIntensity {
		factor = logUniform(rng, highFactorMin, highFactorMax)
	}
	duration := durationMinSecond + rng.Intn(durationMaxSecond-durationMinSecond+1)
	samples := samplesMin + rng.Intn(samplesMax-samplesMin+1)
	hour := rng.Intn(24)
	weekday := rng.Intn(7)
	peers := peersMin + rng.Intn(peersMax-peersMin+1)
	chosen := spec.branches[0]
	if len(spec.branches) > 1 {
		chosen = spec.branches[rng.Intn(len(spec.branches))]
	}

	signals := make([]wardbell.Signal, 0, len(chosen.signals))
	for _, s := range chosen.signals {
		signals = append(signals, wardbell.Signal{
			ID:              s.id,
			Value:           s.base * factor,
			BaselineWindows: baselineWindows,
		})
	}
	peersInvolved := make(map[string]int, len(spec.peerFamilies))
	for _, family := range spec.peerFamilies {
		peersInvolved[family] = peers
	}
	context := wardbell.Context{
		HourLocal:         hour,
		Weekday:           weekday,
		MaintenanceWindow: spec.maintenance || variant == VariantRealDuringMaintenance,
	}
	if len(spec.sleepingFamilies) > 0 {
		context.SleepingLaptopPeersInvolved = make(map[string]int, len(spec.sleepingFamilies))
		for _, family := range spec.sleepingFamilies {
			context.SleepingLaptopPeersInvolved[family] = peers
		}
	}
	window := wardbell.Window{
		Minutes:         windowMinutes,
		Signals:         signals,
		PeersInvolved:   peersInvolved,
		DurationSeconds: duration,
		Samples:         samples,
		Context:         context,
	}
	return window, append([]string(nil), chosen.zones[:peers]...)
}

// logUniform draws from [low, high] uniformly in log space.
func logUniform(rng *rand.Rand, low, high float64) float64 {
	logLow, logHigh := math.Log(low), math.Log(high)
	return math.Exp(logLow + (logHigh-logLow)*rng.Float64())
}
