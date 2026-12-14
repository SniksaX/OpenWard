package wardbell

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// QueryConfig holds the placeholder PromQL templates for each signal and
// family. Templates use the placeholder token {{window}}.
type QueryConfig struct {
	Placeholders bool `json:"placeholders"`
	// History estimates how many complete windows of real Prometheus history
	// exist in the 7d baseline, so baseline_windows can be capped.
	History  string                   `json:"history"`
	Signals  map[string]SignalQueries `json:"signals"`
	Families map[string]FamilyQueries `json:"families"`
}

// SignalQueries are the instant queries for one signal and the placeholder
// baseline size.
type SignalQueries struct {
	Value           string `json:"value"`
	BaselineMedian  string `json:"baseline_median"`
	FiresInBaseline string `json:"fires_in_baseline"`
	BaselineWindows int    `json:"baseline_windows"`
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
	out := QueryConfig{Placeholders: q.Placeholders, History: q.History}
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
	if err := rejectDuplicateKeys(data, "signals", "families"); err != nil {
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
	if strings.TrimSpace(q.History) == "" {
		return errors.New("wardbell: history query is empty")
	}
	if !strings.Contains(q.History, "{{window}}") || !strings.Contains(q.History, "[7d]") {
		return errors.New("wardbell: history query must use [7d] and the {{window}} placeholder")
	}
	if err := validateQuery(q.History, "history", "history"); err != nil {
		return err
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
		if !strings.Contains(queries.BaselineMedian, "[7d:{{window}}]") {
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
