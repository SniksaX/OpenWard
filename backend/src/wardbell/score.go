package wardbell

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Filter IDs are fixed labels.
const (
	FilterMaintenanceWindow = "maintenance_window"
	FilterSleepingLaptops   = "sleeping_laptops"
)

// isolationFamily is never suppressed by the maintenance filter.
const isolationFamily = "isolation_breach"

// Score computes the deterministic placeholder score, band, confidence and
// applied harmless-cause filters for one window.
func Score(window Window) (Output, error) {
	cfg, err := DefaultConfig()
	if err != nil {
		return Output{}, err
	}
	return cfg.Score(window)
}

// Score computes the deterministic placeholder score for one window.
func (c Config) Score(window Window) (Output, error) {
	if err := c.Validate(); err != nil {
		return Output{}, err
	}
	if err := validateWindow(c, window); err != nil {
		return Output{}, err
	}

	// Every observation is kept with its own Value, BaselineMedian,
	// FiresInBaseline and BaselineWindows, sorted by signalObservationLess so
	// the output does not depend on input order.
	observations := SortedObservations(window)

	uncalibrated := false
	for _, signal := range window.Signals {
		if signal.BaselineWindows == 0 {
			uncalibrated = true
			break
		}
	}
	floorSignals := c.floorSignalSet()

	filtered := make(map[string]bool, len(observations))
	filters := make([]FilterApplication, 0, 2)

	// Maintenance suppresses every family except isolation_breach, which is
	// never filtered.
	if window.Context.MaintenanceWindow {
		families := make([]string, 0, len(c.FamilyOrder))
		signals := make([]string, 0)
		for _, family := range c.FamilyOrder {
			if family == isolationFamily {
				continue
			}
			suppressed := make([]string, 0)
			for _, id := range c.Families[family] {
				if len(observations[id]) > 0 && !filtered[id] {
					filtered[id] = true
					suppressed = append(suppressed, id)
				}
			}
			if len(suppressed) > 0 {
				families = append(families, family)
				signals = append(signals, suppressed...)
			}
		}
		if len(signals) > 0 {
			filters = append(filters, FilterApplication{ID: FilterMaintenanceWindow, Families: families, Signals: signals})
		}
	}

	// Sleeping laptops excuse identity and availability signals, but only when
	// every peer involved in that family is counted as a sleeping laptop. A
	// sleeping laptop elsewhere does not excuse this family; a mixed family is
	// not excused.
	if len(window.Context.SleepingLaptopPeersInvolved) > 0 {
		families := make([]string, 0, 2)
		signals := make([]string, 0)
		for _, family := range []string{"identity", "availability"} {
			peers := window.PeersInvolved[family]
			sleeping := window.Context.SleepingLaptopPeersInvolved[family]
			if peers <= 0 || sleeping < peers {
				continue
			}
			suppressed := make([]string, 0)
			for _, id := range c.Families[family] {
				if len(observations[id]) > 0 && !filtered[id] {
					filtered[id] = true
					suppressed = append(suppressed, id)
				}
			}
			if len(suppressed) > 0 {
				families = append(families, family)
				signals = append(signals, suppressed...)
			}
		}
		if len(signals) > 0 {
			filters = append(filters, FilterApplication{ID: FilterSleepingLaptops, Families: families, Signals: signals})
		}
	}

	families := make([]FamilyScore, 0, len(c.FamilyOrder))
	total := 0.0
	familiesFired := 0
	for _, family := range c.FamilyOrder {
		groupOrder := make([]string, 0, len(c.Families[family]))
		groupMax := make(map[string]float64, len(c.Families[family]))
		scores := make([]SignalScore, 0, len(c.Families[family]))
		for _, id := range c.Families[family] {
			if filtered[id] {
				continue
			}
			group := c.Groups[id]
			if group == "" {
				group = id
			}
			// Observations of the same signal ID sum with their own baselines.
			signalX := 0.0
			for _, signal := range observations[id] {
				idf := rawIDF(signal)
				idfNorm := normalizedIDF(signal)
				if signal.BaselineWindows == 0 && floorSignals[id] {
					idfNorm = c.IDFFloorUncalibrated
				}
				intensity := clamp((signal.Value-signal.BaselineMedian)/c.Scales[id], 0, 1)
				signalX += idfNorm * intensity
				scores = append(scores, SignalScore{ID: id, Idf: idf, Intensity: intensity, IDFNorm: idfNorm, Group: group})
			}
			// The group maximum applies only across different signal IDs that
			// share a group; an ungrouped signal is its own group.
			if _, ok := groupMax[group]; !ok {
				groupOrder = append(groupOrder, group)
			}
			if signalX > groupMax[group] {
				groupMax[group] = signalX
			}
		}
		x := 0.0
		for _, group := range groupOrder {
			x += groupMax[group]
		}
		saturation := 0.0
		if x > 0 {
			saturation = x / (x + c.SaturationK)
			familiesFired++
		}
		familyScore := c.Weights[family] * saturation
		total += familyScore
		families = append(families, FamilyScore{ID: family, X: x, Score: familyScore, Signals: scores})
	}

	band := BandIgnore
	floorApplied := false
	floorFamily := ""
FloorLoop:
	for _, floor := range c.Floors {
		for _, family := range families {
			if family.ID != floor.Family {
				continue
			}
			floorX := family.X
			if len(floor.Signals) > 0 {
				floorX = 0
				for _, scored := range family.Signals {
					for _, id := range floor.Signals {
						if scored.ID == id {
							floorX += scored.IDFNorm * scored.Intensity
							break
						}
					}
				}
			}
			if floorX > floor.XAbove {
				band = floor.Band
				floorApplied = true
				floorFamily = floor.Family
				break FloorLoop
			}
		}
	}
	if !floorApplied {
		band = bandForScore(total, c.Bands)
	}

	return Output{
		Score:        total,
		Confidence:   c.confidence(window, familiesFired),
		Uncalibrated: uncalibrated,
		Band:         band,
		FloorApplied: floorApplied,
		FloorFamily:  floorFamily,
		Families:     families,
		Filters:      filters,
	}, nil
}

// floorSignalSet returns every signal that can trigger a floor: any signal of a
// floor with no floor_signals (isolation_breach) and the listed floor_signals.
func (c Config) floorSignalSet() map[string]bool {
	set := make(map[string]bool)
	for _, floor := range c.Floors {
		if len(floor.Signals) == 0 {
			for _, id := range c.Families[floor.Family] {
				set[id] = true
			}
			continue
		}
		for _, id := range floor.Signals {
			set[id] = true
		}
	}
	return set
}

// bandForScore applies the closed band boundaries: a score exactly equal to
// ignore_below is grey and a score exactly equal to grey_below is send_direct.
func bandForScore(score float64, bands Bands) string {
	switch {
	case score < bands.IgnoreBelow:
		return BandIgnore
	case score < bands.GreyBelow:
		return BandGrey
	default:
		return BandSendDirect
	}
}

// confidence is a placeholder weighted mean of four saturating terms. A single
// short blip with one peer, one sample and one family stays low.
func (c Config) confidence(window Window, familiesFired int) float64 {
	peers := 0
	for _, family := range c.FamilyOrder {
		if count := window.PeersInvolved[family]; count > peers {
			peers = count
		}
	}
	duration := clamp(float64(window.DurationSeconds)/c.Confidence.DurationFullSeconds, 0, 1)
	peerTerm := clamp(float64(peers)/c.Confidence.PeersFull, 0, 1)
	samples := clamp(float64(window.Samples)/c.Confidence.SamplesFull, 0, 1)
	families := clamp(float64(familiesFired)/c.Confidence.FamiliesFull, 0, 1)
	value := duration*c.Confidence.DurationWeight +
		peerTerm*c.Confidence.PeersWeight +
		samples*c.Confidence.SamplesWeight +
		families*c.Confidence.FamiliesWeight
	return clamp(value, 0, 1)
}

// rawIDF is the unnormalized placeholder inverse document frequency.
func rawIDF(signal Signal) float64 {
	return math.Log(1 + float64(signal.BaselineWindows)/(1+float64(signal.FiresInBaseline)))
}

// normalizedIDF scales the placeholder idf into [0, 1] by ln(1 + N), so a
// never-seen signal contributes at most 1 before intensity and grouping.
func normalizedIDF(signal Signal) float64 {
	if signal.BaselineWindows <= 0 {
		return 0
	}
	denominator := math.Log(1 + float64(signal.BaselineWindows))
	if denominator <= 0 {
		return 0
	}
	return rawIDF(signal) / denominator
}

// SortedObservations groups window signals by ID in the deterministic order
// used by Score: observations of one ID are sorted by signalObservationLess.
// It is also used by dry-run reporting so raw values line up with scored ones.
func SortedObservations(window Window) map[string][]Signal {
	observations := make(map[string][]Signal, len(window.Signals))
	for _, signal := range window.Signals {
		observations[signal.ID] = append(observations[signal.ID], signal)
	}
	for id := range observations {
		sort.Slice(observations[id], func(i, j int) bool {
			return signalObservationLess(observations[id][i], observations[id][j])
		})
	}
	return observations
}

// signalObservationLess is the deterministic tie-break for observations of one
// signal ID: Value, BaselineMedian, FiresInBaseline and BaselineWindows, all
// ascending. Two observations equal on all four fields score identically.
func signalObservationLess(a, b Signal) bool {
	if a.Value != b.Value {
		return a.Value < b.Value
	}
	if a.BaselineMedian != b.BaselineMedian {
		return a.BaselineMedian < b.BaselineMedian
	}
	if a.FiresInBaseline != b.FiresInBaseline {
		return a.FiresInBaseline < b.FiresInBaseline
	}
	return a.BaselineWindows < b.BaselineWindows
}

func validateWindow(c Config, window Window) error {
	if window.Minutes < 0 {
		return errors.New("wardbell: window minutes must be non-negative")
	}
	if window.DurationSeconds < 0 {
		return errors.New("wardbell: window duration_seconds must be non-negative")
	}
	if window.Samples < 0 {
		return errors.New("wardbell: window samples must be non-negative")
	}
	for family, count := range window.Context.SleepingLaptopPeersInvolved {
		if _, ok := c.Families[family]; !ok {
			return fmt.Errorf("wardbell: unknown family %q in sleeping_laptop_peers_involved", family)
		}
		if family != "identity" && family != "availability" {
			return fmt.Errorf("wardbell: family %q cannot be excused by sleeping_laptop_peers_involved", family)
		}
		if count < 0 {
			return fmt.Errorf("wardbell: sleeping_laptop_peers_involved[%q] must be non-negative", family)
		}
		if count > window.PeersInvolved[family] {
			return fmt.Errorf("wardbell: sleeping_laptop_peers_involved[%q] exceeds peers_involved[%q]", family, family)
		}
	}
	if window.Context.HourLocal < 0 || window.Context.HourLocal > 23 {
		return errors.New("wardbell: context hour_local must be between 0 and 23")
	}
	if window.Context.Weekday < 0 || window.Context.Weekday > 6 {
		return errors.New("wardbell: context weekday must be between 0 and 6")
	}
	for family, count := range window.PeersInvolved {
		if _, ok := c.Families[family]; !ok {
			return fmt.Errorf("wardbell: unknown family %q in peers_involved", family)
		}
		if count < 0 {
			return fmt.Errorf("wardbell: peers_involved[%q] must be non-negative", family)
		}
	}
	for _, signal := range window.Signals {
		if _, ok := c.Scales[signal.ID]; !ok {
			return fmt.Errorf("wardbell: unknown signal %q", signal.ID)
		}
		if !finiteNonNegative(signal.Value) {
			return fmt.Errorf("wardbell: signal %q value must be finite and non-negative", signal.ID)
		}
		if !finiteNonNegative(signal.BaselineMedian) {
			return fmt.Errorf("wardbell: signal %q baseline_median must be finite and non-negative", signal.ID)
		}
		if signal.FiresInBaseline < 0 || signal.BaselineWindows < 0 {
			return fmt.Errorf("wardbell: signal %q baseline counts must be non-negative", signal.ID)
		}
		if signal.FiresInBaseline > signal.BaselineWindows {
			return fmt.Errorf("wardbell: signal %q fires_in_baseline exceeds baseline_windows", signal.ID)
		}
	}
	return nil
}

func finiteNonNegative(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value >= 0
}

func clamp(value, low, high float64) float64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}
