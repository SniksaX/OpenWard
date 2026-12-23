package wardbell

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// JobPlaceholder is the token replaced by the quoted history job label.
const JobPlaceholder = "{{job}}"

// QueryConfig holds the placeholder PromQL templates for each signal and
// family. Templates use the placeholder tokens {{window}} and {{job}}.
type QueryConfig struct {
	Placeholders bool `json:"placeholders"`
	// History estimates how many complete windows of real Prometheus history
	// exist in the 7d baseline, so baseline_windows can be capped. It must be
	// scoped to HistoryJob so an unrelated newer target cannot shrink N.
	History    string `json:"history"`
	HistoryJob string `json:"history_job"`
	// HistoryJob is a placeholder label value matching only the OpenWard
	// scrape job. It is validated and rendered with strconv.Quote.
	Signals  map[string]SignalQueries `json:"signals"`
	Families map[string]FamilyQueries `json:"families"`
	// Offenders supplies the instant vectors used only for the Alertmanager
	// "offenders" annotation and the identity facts. Peer names and endpoints must never be stored in
	// the decision log, traces or verifier input.
	Offenders OffenderQueries `json:"offenders"`
}

// OffenderQueries are per-peer instant queries for the alert mail annotation.
type OffenderQueries struct {
	// IdentityPeers returns one value per identity offender peer with peer,
	// zone and device_type labels (device_type may be empty for the age-only
	// branch). Higher values sort first.
	IdentityPeers string `json:"identity_peers"`
	// IdentityEndpoints returns openward_peer_endpoint_info labels, including
	// the current endpoint and device_type, for the same peers.
	IdentityEndpoints string `json:"identity_endpoints"`
	// IdentityEndpointHistory returns one row per endpoint seen in the 7 days
	// before the current window. The {{window}} offset keeps the current
	// episode out of the history. It is used only for the identity facts.
	IdentityEndpointHistory string `json:"identity_endpoint_history"`
	// IdentityEndpointFlaps returns the endpoint flaps per peer in the window.
	// It is used only for the identity facts.
	IdentityEndpointFlaps string `json:"identity_endpoint_flaps"`
	// DataMovementPeers returns one rx+tx rate per data_movement peer with
	// peer and zone labels. Higher values sort first.
	DataMovementPeers string `json:"data_movement_peers"`
}

// SignalQueries are the instant queries for one signal and the placeholder
// baseline size.
type SignalQueries struct {
	Value           string `json:"value"`
	BaselineMedian  string `json:"baseline_median"`
	FiresInBaseline string `json:"fires_in_baseline"`
}

// FamilyQueries are the instant queries for one family's peers and samples.
type FamilyQueries struct {
	PeersInvolved string `json:"peers_involved"`
	Samples       string `json:"samples"`
}

//go:embed queries.json
var defaultQueriesJSON []byte

var (
	queriesOnce sync.Once
	queriesCfg  QueryConfig
	queriesErr  error
)

// DefaultQueries decodes and validates the embedded placeholder query config.
func DefaultQueries() (QueryConfig, error) {
	queriesOnce.Do(func() {
		queriesCfg, queriesErr = LoadQueries(defaultQueriesJSON)
	})
	if queriesErr != nil {
		return QueryConfig{}, queriesErr
	}
	return cloneQueries(queriesCfg), nil
}

func cloneQueries(q QueryConfig) QueryConfig {
	out := QueryConfig{Placeholders: q.Placeholders, History: q.History, HistoryJob: q.HistoryJob, Offenders: q.Offenders}
	out.Signals = make(map[string]SignalQueries, len(q.Signals))
	for key, value := range q.Signals {
		out.Signals[key] = value
	}
	out.Families = make(map[string]FamilyQueries, len(q.Families))
	for key, value := range q.Families {
		out.Families[key] = value
	}
	return out
}

// LoadQueries decodes strict JSON and validates it against config.json.
func LoadQueries(data []byte) (QueryConfig, error) {
	if err := rejectDuplicateKeys(data, "signals", "families", "offenders"); err != nil {
		return QueryConfig{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var queries QueryConfig
	if err := decoder.Decode(&queries); err != nil {
		return QueryConfig{}, fmt.Errorf("wardbell: decode queries: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return QueryConfig{}, errors.New("wardbell: trailing data after queries")
	}
	if err := queries.Validate(); err != nil {
		return QueryConfig{}, err
	}
	return queries, nil
}

// Validate checks that every configured signal and family has queries and the
// query set has no extra entries.
func (q QueryConfig) Validate() error {
	if !q.Placeholders {
		return errors.New("wardbell: queries must declare placeholders true")
	}
	if !validHistoryJob(q.HistoryJob) {
		return fmt.Errorf("wardbell: history_job %q must be a simple label value", q.HistoryJob)
	}
	if strings.TrimSpace(q.History) == "" {
		return errors.New("wardbell: history query is empty")
	}
	if !strings.Contains(q.History, "{{window}}") || !strings.Contains(q.History, "[7d]") {
		return errors.New("wardbell: history query must use [7d] and the {{window}} placeholder")
	}
	if !strings.Contains(q.History, JobPlaceholder) {
		return errors.New("wardbell: history query must reference the job placeholder")
	}
	rendered := RenderHistoryQuery(q.History, "15m", q.HistoryJob)
	if strings.TrimSpace(rendered) == "" || strings.Contains(rendered, "{{") || strings.Contains(rendered, "}}") {
		return errors.New("wardbell: history query has an unknown placeholder")
	}
	cfg, err := DefaultConfig()
	if err != nil {
		return err
	}
	configuredSignals := make(map[string]bool)
	for _, family := range cfg.FamilyOrder {
		for _, id := range cfg.Families[family] {
			configuredSignals[id] = true
		}
	}
	if len(q.Signals) != len(configuredSignals) {
		return fmt.Errorf("wardbell: queries cover %d signals, config has %d", len(q.Signals), len(configuredSignals))
	}
	for id := range configuredSignals {
		queries, ok := q.Signals[id]
		if !ok {
			return fmt.Errorf("wardbell: missing queries for signal %q", id)
		}
		if err := validateQuery(queries.Value, "value", id); err != nil {
			return err
		}
		if err := validateQuery(queries.BaselineMedian, "baseline_median", id); err != nil {
			return err
		}
		if err := validateQuery(queries.FiresInBaseline, "fires_in_baseline", id); err != nil {
			return err
		}
		if id == "disk_used_high" {
			// disk_used_high is an absolute level signal: its baseline is the
			// constant 70 % floor, not a rolling median.
			if strings.TrimSpace(queries.BaselineMedian) != "vector(0.7)" {
				return fmt.Errorf("wardbell: signal %q baseline_median must be the constant floor vector(0.7)", id)
			}
		} else if !strings.Contains(queries.BaselineMedian, "[7d:{{window}}]") {
			return fmt.Errorf("wardbell: signal %q baseline_median must use the [7d:{{window}}] subquery step", id)
		}
		if !strings.Contains(queries.FiresInBaseline, "[7d:{{window}}]") {
			return fmt.Errorf("wardbell: signal %q fires_in_baseline must use the [7d:{{window}}] subquery step", id)
		}
	}
	for id := range q.Signals {
		if !configuredSignals[id] {
			return fmt.Errorf("wardbell: queries for unknown signal %q", id)
		}
	}
	if len(q.Families) != len(cfg.Families) {
		return errors.New("wardbell: queries must cover every configured family")
	}
	for _, family := range cfg.FamilyOrder {
		queries, ok := q.Families[family]
		if !ok {
			return fmt.Errorf("wardbell: missing queries for family %q", family)
		}
		if err := validateQuery(queries.PeersInvolved, "peers_involved", family); err != nil {
			return err
		}
		if err := validateQuery(queries.Samples, "samples", family); err != nil {
			return err
		}
	}
	for family := range q.Families {
		if _, ok := cfg.Families[family]; !ok {
			return fmt.Errorf("wardbell: queries for unknown family %q", family)
		}
	}
	if err := validateOffenderQuery(q.Offenders.IdentityPeers, "identity_peers", true); err != nil {
		return err
	}
	if err := validateOffenderQuery(q.Offenders.IdentityEndpoints, "identity_endpoints", false); err != nil {
		return err
	}
	if err := validateOffenderQuery(q.Offenders.IdentityEndpointHistory, "identity_endpoint_history", true); err != nil {
		return err
	}
	if err := validateOffenderQuery(q.Offenders.IdentityEndpointFlaps, "identity_endpoint_flaps", true); err != nil {
		return err
	}
	if err := validateOffenderQuery(q.Offenders.DataMovementPeers, "data_movement_peers", true); err != nil {
		return err
	}
	return nil
}

// validateOffenderQuery applies the same placeholder and emptiness checks as
// the signal queries. Window-based offender queries must use {{window}} so the
// annotation always follows the configured scoring window.
func validateOffenderQuery(template, field string, needsWindow bool) error {
	if err := validateQuery(template, "offenders."+field, "offenders"); err != nil {
		return err
	}
	if needsWindow && !strings.Contains(template, "{{window}}") {
		return fmt.Errorf("wardbell: offenders.%s query must use the {{window}} placeholder", field)
	}
	return nil
}

func validateQuery(template, field, owner string) error {
	if strings.TrimSpace(template) == "" {
		return fmt.Errorf("wardbell: %s query for %q is empty", field, owner)
	}
	rendered := RenderQuery(template, "15m")
	if strings.Contains(rendered, "{{") || strings.Contains(rendered, "}}") {
		return fmt.Errorf("wardbell: %s query for %q has an unknown placeholder", field, owner)
	}
	return nil
}

// RenderQuery substitutes the placeholder window token.
func RenderQuery(template, window string) string {
	return strings.ReplaceAll(template, "{{window}}", window)
}

// RenderHistoryQuery substitutes the window and renders the validated job
// label value as a quoted PromQL string, so the label cannot inject PromQL.
func RenderHistoryQuery(template, window, job string) string {
	rendered := RenderQuery(template, window)
	return strings.ReplaceAll(rendered, JobPlaceholder, strconv.Quote(job))
}

// validHistoryJob accepts a simple scrape job label value. The value comes only
// from embedded queries.json and never from the environment.
func validHistoryJob(job string) bool {
	if len(job) == 0 || len(job) > 128 {
		return false
	}
	for i, r := range job {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case i > 0 && (r >= '0' && r <= '9' || r == '.' || r == '-'):
		default:
			return false
		}
	}
	return true
}
