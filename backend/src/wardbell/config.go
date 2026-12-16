// Package wardbell contains the deterministic scoring and verifier contract for
// the Wardbell alert gate. It performs no I/O and uses no clock or randomness.
//
// Every weight, threshold and formula constant in the embedded configuration is
// a placeholder. Nothing has been measured yet.
package wardbell

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
)

// Band values are closed labels.
const (
	BandIgnore     = "ignore"
	BandGrey       = "grey"
	BandSendDirect = "send_direct"
)

//go:embed config.json
var defaultConfigJSON []byte

// Bands holds the placeholder band thresholds.
type Bands struct {
	IgnoreBelow float64 `json:"ignore_below"`
	GreyBelow   float64 `json:"grey_below"`
}

// Floor forces a band when one family exceeds XAbove.
type Floor struct {
	Family  string   `json:"family"`
	XAbove  float64  `json:"x_above"`
	Band    string   `json:"band"`
	Signals []string `json:"floor_signals"`
}

// ConfidenceConfig holds placeholder confidence constants.
type ConfidenceConfig struct {
	DurationFullSeconds float64 `json:"duration_full_seconds"`
	PeersFull           float64 `json:"peers_full"`
	SamplesFull         float64 `json:"samples_full"`
	FamiliesFull        float64 `json:"families_full"`
	DurationWeight      float64 `json:"duration_weight"`
	PeersWeight         float64 `json:"peers_weight"`
	SamplesWeight       float64 `json:"samples_weight"`
	FamiliesWeight      float64 `json:"families_weight"`
}

// Config is the complete placeholder scoring configuration.
type Config struct {
	Placeholders bool                `json:"placeholders"`
	FamilyOrder  []string            `json:"family_order"`
	Weights      map[string]float64  `json:"weights"`
	Families     map[string][]string `json:"families"`
	Scales       map[string]float64  `json:"scales"`
	// Groups optionally maps a signal ID to a correlation group. Signals in
	// the same group contribute max(idf_norm*intensity) once inside a family.
	Groups      map[string]string `json:"groups,omitempty"`
	SaturationK float64           `json:"saturation_k"`
	// IDFFloorUncalibrated is the placeholder idf for floor signals when the
	// baseline history is unavailable.
	IDFFloorUncalibrated float64          `json:"idf_floor_uncalibrated"`
	Bands                Bands            `json:"bands"`
	Floors               []Floor          `json:"floors"`
	Confidence           ConfidenceConfig `json:"confidence"`
}

var (
	defaultOnce sync.Once
	defaultCfg  Config
	defaultErr  error
)

// DefaultConfig decodes and validates the embedded placeholder configuration.
func DefaultConfig() (Config, error) {
	defaultOnce.Do(func() {
		defaultCfg, defaultErr = LoadConfig(defaultConfigJSON)
	})
	if defaultErr != nil {
		return Config{}, defaultErr
	}
	return cloneConfig(defaultCfg), nil
}

func cloneConfig(c Config) Config {
	out := c
	out.FamilyOrder = append([]string(nil), c.FamilyOrder...)
	out.Weights = make(map[string]float64, len(c.Weights))
	for key, value := range c.Weights {
		out.Weights[key] = value
	}
	out.Families = make(map[string][]string, len(c.Families))
	for key, value := range c.Families {
		out.Families[key] = append([]string(nil), value...)
	}
	out.Scales = make(map[string]float64, len(c.Scales))
	for key, value := range c.Scales {
		out.Scales[key] = value
	}
	out.Groups = make(map[string]string, len(c.Groups))
	for key, value := range c.Groups {
		out.Groups[key] = value
	}
	out.Floors = append([]Floor(nil), c.Floors...)
	return out
}

// LoadConfig decodes strict JSON and validates the configuration.
func LoadConfig(data []byte) (Config, error) {
	if err := rejectDuplicateKeys(data, "scales", "families", "weights", "groups"); err != nil {
		return Config{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var cfg Config
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("wardbell: decode config: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("wardbell: trailing data after config")
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks the placeholder configuration for consistency.
func (c Config) Validate() error {
	if !c.Placeholders {
		return errors.New("wardbell: config must declare placeholders true")
	}
	if len(c.FamilyOrder) == 0 {
		return errors.New("wardbell: family_order is empty")
	}
	seenFamily := make(map[string]bool, len(c.FamilyOrder))
	for _, family := range c.FamilyOrder {
		if family == "" || seenFamily[family] {
			return fmt.Errorf("wardbell: invalid or duplicate family_order entry %q", family)
		}
		seenFamily[family] = true
		if _, ok := c.Families[family]; !ok {
			return fmt.Errorf("wardbell: family %q has no signals", family)
		}
		if _, ok := c.Weights[family]; !ok {
			return fmt.Errorf("wardbell: family %q has no weight", family)
		}
	}
	if len(c.Families) != len(seenFamily) || len(c.Weights) != len(seenFamily) {
		return errors.New("wardbell: families, weights and family_order must cover the same families")
	}

	weightSum := 0.0
	for _, family := range c.FamilyOrder {
		weight := c.Weights[family]
		if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0 {
			return fmt.Errorf("wardbell: weight for %q must be positive", family)
		}
		weightSum += weight
	}
	if math.Abs(weightSum-100) > 1e-6 {
		return fmt.Errorf("wardbell: family weights must sum to 100, got %v", weightSum)
	}

	signals := make(map[string]string)
	for _, family := range c.FamilyOrder {
		familySignals := c.Families[family]
		if len(familySignals) == 0 {
			return fmt.Errorf("wardbell: family %q has no signals", family)
		}
		for _, signal := range familySignals {
			if signal == "" {
				return fmt.Errorf("wardbell: family %q has an empty signal id", family)
			}
			if previous, exists := signals[signal]; exists {
				return fmt.Errorf("wardbell: duplicate signal %q in %q and %q", signal, previous, family)
			}
			signals[signal] = family
		}
	}
	if len(c.Scales) != len(signals) {
		return errors.New("wardbell: scales must cover exactly the configured signals")
	}
	for signal := range signals {
		scale, ok := c.Scales[signal]
		if !ok {
			return fmt.Errorf("wardbell: missing scale for signal %q", signal)
		}
		if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
			return fmt.Errorf("wardbell: scale for %q must be positive", signal)
		}
	}
	for signal := range c.Scales {
		if _, ok := signals[signal]; !ok {
			return fmt.Errorf("wardbell: scale for unknown signal %q", signal)
		}
	}
	for signal, group := range c.Groups {
		if _, ok := signals[signal]; !ok {
			return fmt.Errorf("wardbell: group for unknown signal %q", signal)
		}
		if !validGroupName(group) {
			return fmt.Errorf("wardbell: invalid group %q for signal %q", group, signal)
		}
	}

	if math.IsNaN(c.SaturationK) || math.IsInf(c.SaturationK, 0) || c.SaturationK <= 0 {
		return errors.New("wardbell: saturation_k must be positive")
	}
	if math.IsNaN(c.IDFFloorUncalibrated) || math.IsInf(c.IDFFloorUncalibrated, 0) || c.IDFFloorUncalibrated <= 0 {
		return errors.New("wardbell: idf_floor_uncalibrated must be positive")
	}
	if math.IsNaN(c.Bands.IgnoreBelow) || math.IsInf(c.Bands.IgnoreBelow, 0) || c.Bands.IgnoreBelow < 0 {
		return errors.New("wardbell: bands.ignore_below must be finite and non-negative")
	}
	if math.IsNaN(c.Bands.GreyBelow) || math.IsInf(c.Bands.GreyBelow, 0) || c.Bands.GreyBelow <= c.Bands.IgnoreBelow {
		return errors.New("wardbell: bands.grey_below must be finite and above bands.ignore_below")
	}

	if len(c.Floors) == 0 {
		return errors.New("wardbell: floors must not be empty")
	}
	floorFamilies := make(map[string]bool, len(c.Floors))
	hasIsolationFloor := false
	for _, floor := range c.Floors {
		if _, ok := c.Families[floor.Family]; !ok {
			return fmt.Errorf("wardbell: floor family %q is unknown", floor.Family)
		}
		if floorFamilies[floor.Family] {
			return fmt.Errorf("wardbell: duplicate floor for family %q", floor.Family)
		}
		floorFamilies[floor.Family] = true
		if math.IsNaN(floor.XAbove) || math.IsInf(floor.XAbove, 0) || floor.XAbove < 0 {
			return fmt.Errorf("wardbell: floor x_above for %q must be finite and non-negative", floor.Family)
		}
		switch floor.Band {
		case BandIgnore, BandGrey, BandSendDirect:
		default:
			return fmt.Errorf("wardbell: floor band %q is not a known band", floor.Band)
		}
		seenSignal := make(map[string]bool, len(floor.Signals))
		for _, signal := range floor.Signals {
			if seenSignal[signal] {
				return fmt.Errorf("wardbell: duplicate floor signal %q for %q", signal, floor.Family)
			}
			seenSignal[signal] = true
			found := false
			for _, familySignal := range c.Families[floor.Family] {
				if familySignal == signal {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("wardbell: floor signal %q is not in family %q", signal, floor.Family)
			}
		}
		if floor.Family == "isolation_breach" {
			if len(floor.Signals) != 0 {
				return errors.New("wardbell: isolation_breach floor must apply to any signal")
			}
			if floor.Band == BandSendDirect {
				hasIsolationFloor = true
			}
		}
	}
	if !hasIsolationFloor {
		return errors.New("wardbell: isolation_breach needs a send_direct floor")
	}

	confidence := c.Confidence
	for name, value := range map[string]float64{
		"duration_full_seconds": confidence.DurationFullSeconds,
		"peers_full":            confidence.PeersFull,
		"samples_full":          confidence.SamplesFull,
		"families_full":         confidence.FamiliesFull,
		"duration_weight":       confidence.DurationWeight,
		"peers_weight":          confidence.PeersWeight,
		"samples_weight":        confidence.SamplesWeight,
		"families_weight":       confidence.FamiliesWeight,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
			return fmt.Errorf("wardbell: confidence %s must be positive", name)
		}
	}
	confidenceWeightSum := confidence.DurationWeight + confidence.PeersWeight + confidence.SamplesWeight + confidence.FamiliesWeight
	if math.Abs(confidenceWeightSum-1) > 1e-6 {
		return fmt.Errorf("wardbell: confidence weights must sum to 1, got %v", confidenceWeightSum)
	}
	return nil
}

// validGroupName accepts the placeholder correlation group names.
func validGroupName(group string) bool {
	if group == "" || len(group) > 64 {
		return false
	}
	for _, r := range group {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
