package wardbell

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

// Allowed zones are the closed set the verifier input may name.
var allowedZones = map[string]bool{
	"admin":         true,
	"hidden_server": true,
	"shared_server": true,
	"employee":      true,
	"gamer":         true,
	"guest":         true,
}

// VerifierSignal is the numbers-only form of one scored signal.
type VerifierSignal struct {
	ID        string  `json:"id"`
	Idf       float64 `json:"idf"`
	Intensity float64 `json:"intensity"`
}

// VerifierFamily is the numbers-only form of one scored family.
type VerifierFamily struct {
	ID      string           `json:"id"`
	X       float64          `json:"x"`
	Score   float64          `json:"score"`
	Signals []VerifierSignal `json:"signals"`
}

// VerifierPeer is a per-window peer reference with a closed-set zone.
type VerifierPeer struct {
	Ref      string   `json:"ref"`
	Zone     string   `json:"zone"`
	Families []string `json:"families"`
}

// VerifierInput is the numbers-only input sent to a verifier. It contains no
// IP addresses, no peer names, no free text, and no secret values.
type VerifierInput struct {
	Score             float64          `json:"score"`
	Confidence        float64          `json:"confidence"`
	Uncalibrated      bool             `json:"uncalibrated"`
	Band              string           `json:"band"`
	FloorApplied      bool             `json:"floor_applied"`
	Minutes           int              `json:"minutes"`
	DurationSeconds   int              `json:"duration_seconds"`
	Samples           int              `json:"samples"`
	HourLocal         int              `json:"hour_local"`
	Weekday           int              `json:"weekday"`
	MaintenanceWindow bool             `json:"maintenance_window"`
	FilterIDs         []string         `json:"filter_ids"`
	Families          []VerifierFamily `json:"families"`
	Peers             []VerifierPeer   `json:"peers"`
	Zones             []string         `json:"zones"`
}

// BuildVerifierInput converts a scored window into the numbers-only verifier
// input. peerZones supplies the closed-set zone for each per-window peer ref
// p1..pn, where n is the highest peers_involved count. Peers are rebuilt from
// the per-family counts only.
func BuildVerifierInput(window Window, output Output, peerZones []string) (VerifierInput, error) {
	cfg, err := DefaultConfig()
	if err != nil {
		return VerifierInput{}, err
	}
	if err := validateWindow(cfg, window); err != nil {
		return VerifierInput{}, err
	}
	peers := 0
	for _, count := range window.PeersInvolved {
		if count > peers {
			peers = count
		}
	}
	if len(peerZones) != peers {
		return VerifierInput{}, fmt.Errorf("wardbell: peer zones = %d, want %d", len(peerZones), peers)
	}
	for _, zone := range peerZones {
		if !allowedZones[zone] {
			return VerifierInput{}, fmt.Errorf("wardbell: zone %q is not allowed", zone)
		}
	}
	peerRefs := make([]VerifierPeer, 0, peers)
	for i := 0; i < peers; i++ {
		peerRefs = append(peerRefs, VerifierPeer{Ref: fmt.Sprintf("p%d", i+1), Zone: peerZones[i], Families: []string{}})
	}
	for _, family := range cfg.FamilyOrder {
		count := window.PeersInvolved[family]
		for i := 0; i < count; i++ {
			peerRefs[i].Families = append(peerRefs[i].Families, family)
		}
	}
	zones := make([]string, 0, peers)
	seenZone := make(map[string]bool, peers)
	for _, peer := range peerRefs {
		if !seenZone[peer.Zone] {
			seenZone[peer.Zone] = true
			zones = append(zones, peer.Zone)
		}
	}

	families := make([]VerifierFamily, 0, len(output.Families))
	for _, family := range output.Families {
		signals := make([]VerifierSignal, 0, len(family.Signals))
		for _, signal := range family.Signals {
			if !finiteNonNegative(signal.Idf) || !finiteNonNegative(signal.Intensity) {
				return VerifierInput{}, errors.New("wardbell: non-finite scored signal")
			}
			signals = append(signals, VerifierSignal{ID: signal.ID, Idf: signal.Idf, Intensity: signal.Intensity})
		}
		if !finiteNonNegative(family.X) || !finiteNonNegative(family.Score) {
			return VerifierInput{}, errors.New("wardbell: non-finite family score")
		}
		families = append(families, VerifierFamily{ID: family.ID, X: family.X, Score: family.Score, Signals: signals})
	}
	filterIDs := make([]string, 0, len(output.Filters))
	for _, filter := range output.Filters {
		switch filter.ID {
		case FilterMaintenanceWindow, FilterSleepingLaptops:
			filterIDs = append(filterIDs, filter.ID)
		default:
			return VerifierInput{}, fmt.Errorf("wardbell: unknown filter id %q", filter.ID)
		}
	}
	switch output.Band {
	case BandIgnore, BandGrey, BandSendDirect:
	default:
		return VerifierInput{}, fmt.Errorf("wardbell: unknown band %q", output.Band)
	}

	return VerifierInput{
		Score:             output.Score,
		Confidence:        output.Confidence,
		Uncalibrated:      output.Uncalibrated,
		Band:              output.Band,
		FloorApplied:      output.FloorApplied,
		Minutes:           window.Minutes,
		DurationSeconds:   window.DurationSeconds,
		Samples:           window.Samples,
		HourLocal:         window.Context.HourLocal,
		Weekday:           window.Context.Weekday,
		MaintenanceWindow: window.Context.MaintenanceWindow,
		FilterIDs:         filterIDs,
		Families:          families,
		Peers:             peerRefs,
		Zones:             zones,
	}, nil
}

// JSON renders the verifier input deterministically.
func (in VerifierInput) JSON() ([]byte, error) {
	return json.Marshal(in)
}

// Summary renders a deterministic template summary from the numbers. It uses
// only fixed words, closed identifiers and numbers, never model output.
func (in VerifierInput) Summary() string {
	families := make([]FamilyScore, 0, len(in.Families))
	for _, family := range in.Families {
		families = append(families, FamilyScore{ID: family.ID, X: family.X})
	}
	return formatSummary(in.Band, in.FloorApplied, in.Uncalibrated, in.Score, in.Confidence, in.DurationSeconds, in.Samples, len(in.Peers), families, in.FilterIDs)
}

// SummaryFromScore renders the same deterministic summary for a scored window,
// so alert annotations and the verifier input share one template.
func SummaryFromScore(window Window, output Output) string {
	peers := 0
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		if count := window.PeersInvolved[family.ID]; count > peers {
			peers = count
		}
	}
	filterIDs := make([]string, 0, len(output.Filters))
	for _, filter := range output.Filters {
		filterIDs = append(filterIDs, filter.ID)
	}
	return formatSummary(output.Band, output.FloorApplied, output.Uncalibrated, output.Score, output.Confidence, window.DurationSeconds, window.Samples, peers, output.Families, filterIDs)
}

func formatSummary(band string, floor, uncalibrated bool, score, confidence float64, durationSeconds, samples, peers int, families []FamilyScore, filterIDs []string) string {
	parts := make([]string, 0, len(families))
	for _, family := range families {
		if family.X > 0 {
			parts = append(parts, fmt.Sprintf("%s=%.2f", family.ID, family.X))
		}
	}
	familyText := strings.Join(parts, ",")
	if familyText == "" {
		familyText = "none"
	}
	filterText := strings.Join(filterIDs, ",")
	if filterText == "" {
		filterText = "none"
	}
	return fmt.Sprintf("band=%s floor=%t uncalibrated=%t score=%.2f confidence=%.2f duration_seconds=%d samples=%d peers=%d families=%s filters=%s",
		band, floor, uncalibrated, score, confidence, durationSeconds, samples, peers, familyText, filterText)
}

// VerifierDecision is the closed set of verifier decisions.
type VerifierDecision string

const (
	VerifierNotify   VerifierDecision = "notify"
	VerifierSuppress VerifierDecision = "suppress"
	VerifierEscalate VerifierDecision = "escalate"
)

// ReasonCode is the closed set of verifier reason codes.
type ReasonCode string

const (
	ReasonScanPattern       ReasonCode = "scan_pattern"
	ReasonKeyCompromise     ReasonCode = "key_compromise_suspected"
	ReasonKnownBackupWindow ReasonCode = "known_backup_window"
	ReasonLaptopSleep       ReasonCode = "laptop_sleep"
	ReasonBenignTransfer    ReasonCode = "benign_transfer"
	ReasonTransientBlip     ReasonCode = "transient_blip"
	ReasonServiceFailure    ReasonCode = "service_failure"
	ReasonUnknown           ReasonCode = "unknown"
)

// VerifierOutput is the strict verifier output required by the contract.
type VerifierOutput struct {
	Decision   VerifierDecision `json:"decision"`
	ReasonCode ReasonCode       `json:"reason_code"`
	Confidence float64          `json:"confidence"`
}

// ErrEmptyOutput marks an empty verifier response.
var ErrEmptyOutput = errors.New("wardbell: empty verifier output")

// ParseVerifierOutput parses and strictly validates verifier JSON. Unknown
// fields, missing fields, trailing data, unknown enums and out-of-range
// confidence are rejected.
func ParseVerifierOutput(raw []byte) (VerifierOutput, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return VerifierOutput{}, ErrEmptyOutput
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	var fields struct {
		Decision   *string  `json:"decision"`
		ReasonCode *string  `json:"reason_code"`
		Confidence *float64 `json:"confidence"`
	}
	if err := decoder.Decode(&fields); err != nil {
		return VerifierOutput{}, fmt.Errorf("wardbell: verifier output: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return VerifierOutput{}, errors.New("wardbell: trailing data after verifier output")
	}
	if fields.Decision == nil || fields.ReasonCode == nil || fields.Confidence == nil {
		return VerifierOutput{}, errors.New("wardbell: verifier output is missing a required field")
	}
	decision := VerifierDecision(*fields.Decision)
	switch decision {
	case VerifierNotify, VerifierSuppress, VerifierEscalate:
	default:
		return VerifierOutput{}, fmt.Errorf("wardbell: unknown verifier decision %q", *fields.Decision)
	}
	reason := ReasonCode(*fields.ReasonCode)
	switch reason {
	case ReasonScanPattern, ReasonKeyCompromise, ReasonKnownBackupWindow, ReasonLaptopSleep,
		ReasonBenignTransfer, ReasonTransientBlip, ReasonServiceFailure, ReasonUnknown:
	default:
		return VerifierOutput{}, fmt.Errorf("wardbell: unknown reason code %q", *fields.ReasonCode)
	}
	confidence := *fields.Confidence
	if math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
		return VerifierOutput{}, errors.New("wardbell: verifier confidence out of range")
	}
	return VerifierOutput{Decision: decision, ReasonCode: reason, Confidence: confidence}, nil
}

// Action is the final gate action.
type Action string

const (
	ActionNotify   Action = "notify"
	ActionSuppress Action = "suppress"
)

// Failure reasons for fail-open decisions.
const (
	FailureTimeout       = "timeout"
	FailureError         = "error"
	FailureEmpty         = "empty"
	FailureInvalidOutput = "invalid_output"
	FailureBandNotGrey   = "band_not_grey"
	FailureFloorApplied  = "floor_applied"
	FailureShadowMode    = "shadow_mode"
)

// Decision is the result of the fail-open gate. Verdict is kept for logging.
type Decision struct {
	Action  Action          `json:"action"`
	Verdict *VerifierOutput `json:"verdict,omitempty"`
	Failure string          `json:"failure,omitempty"`
	Shadow  bool            `json:"shadow"`
}

// Decider carries the band, floor and shadow-mode context for Decide.
type Decider struct {
	Band         string
	FloorApplied bool
	Shadow       bool
}

// Decide is the fail-open gate. Any error, timeout, empty or invalid output,
// non-grey band, applied floor or shadow mode ends in notify. Suppress is
// returned only for a fully valid, non-shadow suppress verdict on a grey band
// without a floor.
func (d Decider) Decide(raw []byte, err error, timedOut bool) Decision {
	fail := func(reason string) Decision {
		return Decision{Action: ActionNotify, Failure: reason, Shadow: d.Shadow}
	}
	if timedOut {
		return fail(FailureTimeout)
	}
	if err != nil {
		return fail(FailureError)
	}
	verdict, parseErr := ParseVerifierOutput(raw)
	if parseErr != nil {
		if errors.Is(parseErr, ErrEmptyOutput) {
			return fail(FailureEmpty)
		}
		return fail(FailureInvalidOutput)
	}
	switch verdict.Decision {
	case VerifierNotify, VerifierEscalate:
		return Decision{Action: ActionNotify, Verdict: &verdict, Shadow: d.Shadow}
	case VerifierSuppress:
		if d.Shadow {
			return Decision{Action: ActionNotify, Verdict: &verdict, Failure: FailureShadowMode, Shadow: true}
		}
		if d.Band != BandGrey {
			return Decision{Action: ActionNotify, Verdict: &verdict, Failure: FailureBandNotGrey}
		}
		if d.FloorApplied {
			return Decision{Action: ActionNotify, Verdict: &verdict, Failure: FailureFloorApplied}
		}
		return Decision{Action: ActionSuppress, Verdict: &verdict}
	default:
		return fail(FailureInvalidOutput)
	}
}

// Decide is the fail-open helper for callers without band context. It never
// suppresses because suppression needs the grey-band and no-floor context.
func Decide(raw []byte, err error, timedOut bool) Decision {
	return Decider{Band: BandSendDirect}.Decide(raw, err, timedOut)
}
