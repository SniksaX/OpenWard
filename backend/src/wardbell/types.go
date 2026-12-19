package wardbell

import "encoding/json"

// Signal is one typed observation for a window. Intensity is derived by the
// scorer from Value, BaselineMedian and the configured per-signal scale.
type Signal struct {
	ID              string  `json:"id"`
	Value           float64 `json:"value"`
	BaselineMedian  float64 `json:"baseline_median"`
	FiresInBaseline int     `json:"fires_in_baseline"`
	BaselineWindows int     `json:"baseline_windows"`
}

// Context carries the known-harmless hints and local time for a window.
// SleepingLaptopPeersInvolved maps a family to the number of peers involved in
// that family that are sleeping laptops. Only identity and availability use it.
type Context struct {
	MaintenanceWindow           bool           `json:"maintenance_window"`
	SleepingLaptopPeersInvolved map[string]int `json:"sleeping_laptop_peers_involved,omitempty"`
	HourLocal                   int            `json:"hour_local"`
	Weekday                     int            `json:"weekday"`
}

// Window is the input for one scoring window.
type Window struct {
	Minutes         int            `json:"minutes"`
	Signals         []Signal       `json:"signals"`
	PeersInvolved   map[string]int `json:"peers_involved"`
	DurationSeconds int            `json:"duration_seconds"`
	Samples         int            `json:"samples"`
	// FamilyDurationSeconds and FamilySamples optionally override the global
	// duration and samples for one family. Missing entries use DurationSeconds
	// and Samples, so synthetic traces and older callers keep the global input.
	FamilyDurationSeconds map[string]int `json:"family_duration_seconds,omitempty"`
	FamilySamples         map[string]int `json:"family_samples,omitempty"`
	// ConfidencePartial marks confidence computed without full history.
	ConfidencePartial bool    `json:"confidence_partial,omitempty"`
	Context           Context `json:"context"`
}

// SignalScore is the scored form of one observed signal.
type SignalScore struct {
	ID        string  `json:"id"`
	Idf       float64 `json:"idf"`
	Intensity float64 `json:"intensity"`
	IDFNorm   float64 `json:"idf_norm"`
	Group     string  `json:"group"`
	// X is the contribution of this observation, idf_norm * intensity. It is
	// internal to the log/breakdown paths and is not part of the scored output
	// JSON, which stays unchanged.
	X float64 `json:"-"`
}

// FamilyScore is the scored form of one family.
type FamilyScore struct {
	ID      string        `json:"id"`
	X       float64       `json:"x"`
	Score   float64       `json:"score"`
	Signals []SignalScore `json:"signals"`
}

// FilterApplication reports one harmless-cause filter and what it suppressed.
type FilterApplication struct {
	ID       string   `json:"id"`
	Families []string `json:"families"`
	Signals  []string `json:"signals"`
}

// Output is the deterministic scoring result.
type Output struct {
	Score             float64             `json:"score"`
	Confidence        float64             `json:"confidence"`
	ConfidencePartial bool                `json:"confidence_partial,omitempty"`
	Uncalibrated      bool                `json:"uncalibrated"`
	Band              string              `json:"band"`
	FloorApplied      bool                `json:"floor_applied"`
	FloorFamily       string              `json:"floor_family,omitempty"`
	Families          []FamilyScore       `json:"families"`
	Filters           []FilterApplication `json:"filters"`
}

// JSON renders the output deterministically. Slices are in config order and no
// maps are present, so the same input produces byte-identical output.
func (o Output) JSON() ([]byte, error) {
	return json.Marshal(o)
}
