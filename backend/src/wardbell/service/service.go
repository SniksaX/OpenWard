// Package service runs the Wardbell alert gate. It reads only the Prometheus
// HTTP API, posts alerts to the optional Alertmanager URL, and never writes to
// WireGuard, the firewall or the OpenWard database. It needs no credentials
// other than what the Alertmanager URL itself may require. No LLM client exists
// in this phase; the only verifier is a noop that returns an error, so the gate
// always falls open to notify.
//
// Every threshold, window, dedup delay and baseline size used here is a
// placeholder and is labeled as such where it is defined.
package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"openward/src/wardbell"
)

// Placeholder defaults and protocol constants.
const (
	DefaultPrometheusURL   = "http://127.0.0.1:9090"
	DefaultAlertmanagerURL = "http://127.0.0.1:9093"
	DefaultInterval        = 60 * time.Second
	DefaultWindow          = 15 * time.Minute
	// HTTPTimeout bounds every Prometheus and Alertmanager HTTP call.
	HTTPTimeout = 5 * time.Second
	// MaxResponseBytes caps a Prometheus or Alertmanager response body.
	MaxResponseBytes = 1 << 20
	// PlaceholderDedupWindow is the placeholder re-post suppression window.
	PlaceholderDedupWindow = 10 * time.Minute
	// PlaceholderFiringTTL is the explicit endsAt lifetime of every firing
	// alert: the placeholder dedup window plus the 5 minute Alertmanager
	// resolve_timeout margin. Both values are placeholders.
	PlaceholderFiringTTL = PlaceholderDedupWindow + 5*time.Minute
	// PlaceholderResolveTicks is the number of consecutive ignore ticks before
	// an active alert is resolved.
	PlaceholderResolveTicks = 2
	// PlaceholderTopFamilies is the number of family scores put in annotations.
	PlaceholderTopFamilies = 3
	// maxWholeNumber bounds integer query results.
	maxWholeNumber = 1e9
	// baselineSpan is the placeholder 7d baseline span; baseline_windows is
	// computed as baselineSpan / window so the subquery step equals window.
	baselineSpan = 7 * 24 * time.Hour
	// activeModeEnabled is false until a real verifier exists. Flip it to true
	// when the verifier can suppress safely; until then active is rejected.
	activeModeEnabled = false
)

// Mode is the service mode.
type Mode string

const (
	ModeOff    Mode = "off"
	ModeShadow Mode = "shadow"
	ModeActive Mode = "active"
)

// Config is the service configuration.
type Config struct {
	PrometheusURL   string
	AlertmanagerURL string
	Interval        time.Duration
	Window          time.Duration
	Mode            Mode
	// MaintenanceUntil is the RFC3339 end of the maintenance window. Empty,
	// invalid or past values mean maintenance is off.
	MaintenanceUntil time.Time
	Client           *http.Client
	Now              func() time.Time
	Verifier         Verifier
	Queries          wardbell.QueryConfig
}

// ConfigFromEnv reads the WARDBELL_* environment variables with placeholder
// defaults. Invalid URLs, durations, modes or maintenance values are rejected.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		PrometheusURL:   DefaultPrometheusURL,
		AlertmanagerURL: DefaultAlertmanagerURL,
		Interval:        DefaultInterval,
		Window:          DefaultWindow,
		Mode:            ModeShadow,
	}
	if value := strings.TrimSpace(getenv("WARDBELL_PROMETHEUS_URL")); value != "" {
		cfg.PrometheusURL = value
	}
	if value := strings.TrimSpace(getenv("WARDBELL_ALERTMANAGER_URL")); value != "" {
		cfg.AlertmanagerURL = value
	}
	if value := strings.TrimSpace(getenv("WARDBELL_INTERVAL")); value != "" {
		interval, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("WARDBELL_INTERVAL: %w", err)
		}
		cfg.Interval = interval
	}
	if value := strings.TrimSpace(getenv("WARDBELL_WINDOW")); value != "" {
		window, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("WARDBELL_WINDOW: %w", err)
		}
		cfg.Window = window
	}
	if value := strings.ToLower(strings.TrimSpace(getenv("WARDBELL_MODE"))); value != "" {
		switch Mode(value) {
		case ModeOff, ModeShadow, ModeActive:
			cfg.Mode = Mode(value)
		default:
			return Config{}, fmt.Errorf("WARDBELL_MODE must be off, shadow or active, got %q", value)
		}
	}
	// MaintenanceUntil is an RFC3339 end time. Empty or invalid values mean
	// off; a past value is off at evaluation time against the injectable clock.
	if value := strings.TrimSpace(getenv("WARDBELL_MAINTENANCE_UNTIL")); value != "" {
		if until, err := time.Parse(time.RFC3339, value); err == nil {
			cfg.MaintenanceUntil = until
		}
	}
	queries, err := wardbell.DefaultQueries()
	if err != nil {
		return Config{}, err
	}
	cfg.Queries = queries
	if err := validateConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validateConfig(cfg Config) error {
	if err := validateHTTPURL("WARDBELL_PROMETHEUS_URL", cfg.PrometheusURL); err != nil {
		return err
	}
	if err := validateHTTPURL("WARDBELL_ALERTMANAGER_URL", cfg.AlertmanagerURL); err != nil {
		return err
	}
	if cfg.Interval <= 0 {
		return errors.New("WARDBELL_INTERVAL must be positive")
	}
	if cfg.Window <= 0 {
		return errors.New("WARDBELL_WINDOW must be positive")
	}
	if _, err := windowToken(cfg.Window); err != nil {
		return err
	}
	if _, err := baselineWindows(cfg.Window); err != nil {
		return err
	}
	switch cfg.Mode {
	case ModeOff, ModeShadow:
	case ModeActive:
		if !activeModeEnabled {
			return errors.New("WARDBELL_MODE=active is disabled until a real verifier exists; use off or shadow")
		}
	default:
		return fmt.Errorf("WARDBELL_MODE must be off, shadow or active, got %q", cfg.Mode)
	}
	return nil
}

func validateHTTPURL(name, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%s must use http or https", name)
	}
	if parsed.Host == "" {
		return fmt.Errorf("%s must include a host", name)
	}
	return nil
}

// baselineWindows returns the placeholder baseline window count for a window.
// The window must divide the 7d baseline span so the subquery step equals the
// window and count_over_time cannot exceed the count.
func baselineWindows(window time.Duration) (int, error) {
	if window <= 0 || baselineSpan%window != 0 {
		return 0, errors.New("WARDBELL_WINDOW must divide the 7d baseline")
	}
	return int(baselineSpan / window), nil
}

// availableWindows floors a Prometheus history estimate to whole windows. The
// service caps baseline_windows at min(configured, available) so a young
// Prometheus does not make every signal look rare.
func availableWindows(value float64) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, errors.New("history windows must be finite and non-negative")
	}
	if value > maxWholeNumber {
		value = maxWholeNumber
	}
	return int(math.Floor(value)), nil
}

func windowToken(window time.Duration) (string, error) {
	if window < time.Second || window%time.Second != 0 {
		return "", errors.New("WARDBELL_WINDOW must be a whole number of seconds")
	}
	seconds := int64(window / time.Second)
	if seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60), nil
	}
	return fmt.Sprintf("%ds", seconds), nil
}

// Verifier is the optional middle-band verifier. This phase ships only a noop
// implementation that always errors, so the gate fails open.
type Verifier interface {
	Verify(ctx context.Context, window wardbell.Window, output wardbell.Output) ([]byte, error)
}

// NoopVerifier always returns an error and never calls a model.
type NoopVerifier struct{}

// Verify implements Verifier.
func (NoopVerifier) Verify(context.Context, wardbell.Window, wardbell.Output) ([]byte, error) {
	return nil, errors.New("noop verifier: no verifier configured")
}

// Decision is the JSON decision printed as one line per tick.
type Decision struct {
	Mode              string                   `json:"mode"`
	Time              string                   `json:"time,omitempty"`
	DryRun            bool                     `json:"dry_run,omitempty"`
	Band              string                   `json:"band"`
	Score             float64                  `json:"score"`
	Confidence        float64                  `json:"confidence"`
	DurationSeconds   int                      `json:"duration_seconds,omitempty"`
	Samples           int                      `json:"samples,omitempty"`
	ConfidencePartial bool                     `json:"confidence_partial,omitempty"`
	Uncalibrated      bool                     `json:"uncalibrated"`
	FloorApplied      bool                     `json:"floor_applied"`
	FloorFamily       string                   `json:"floor_family,omitempty"`
	Families          []DryRunFamily           `json:"families,omitempty"`
	Signals           []DecisionSignal         `json:"signals,omitempty"`
	HistoryFailure    bool                     `json:"history_failure,omitempty"`
	TopFamily         string                   `json:"top_family"`
	Action            string                   `json:"action"`
	Verifier          *wardbell.VerifierOutput `json:"verifier,omitempty"`
	VerifierFailure   string                   `json:"verifier_failure,omitempty"`
	SelfFailure       bool                     `json:"self_failure,omitempty"`
	Posted            bool                     `json:"posted"`
	Deduplicated      bool                     `json:"deduplicated,omitempty"`
	Resolved          bool                     `json:"resolved,omitempty"`
	PostFailure       bool                     `json:"post_failure,omitempty"`

	// IdentityFacts are informative only and never change the score or band.
	// IdentityFactsFailure is true when the facts lookup ran and failed.
	IdentityFacts        []IdentityFact `json:"identity_facts,omitempty"`
	IdentityFactsFailure bool           `json:"identity_facts_failure,omitempty"`
}

// DryRunFamily is one contributing family in the JSON printed by "once".
type DryRunFamily = wardbell.FamilyBreakdown

// DryRunSignal is one contributing signal observation in the JSON printed by
// "once". It carries only IDs and numbers, never a peer name or IP.
type DryRunSignal = wardbell.SignalBreakdown

// DecisionSignal is one active signal in the decision log. It carries only
// closed signal/family names and numbers, never peer names, IPs or free text.
type DecisionSignal struct {
	Name           string  `json:"name"`
	Family         string  `json:"family"`
	Value          float64 `json:"value"`
	BaselineMedian float64 `json:"baseline_median"`
	Intensity      float64 `json:"intensity"`
	IDFNorm        float64 `json:"idf_norm"`
	X              float64 `json:"x"`
}

// Service is one Wardbell gate instance.
type Service struct {
	cfg      Config
	client   *http.Client
	queries  wardbell.QueryConfig
	now      func() time.Time
	verifier Verifier
	state    alertState

	// Serve confidence state: consecutive nonzero ticks per family and the
	// timestamps of evaluation ticks with data in the current window.
	familyRuns map[string]int
	dataTicks  []time.Time
}

type alertState struct {
	active       *activeAlert
	history      *activeAlert
	ignoreStreak int
}

type activeAlert struct {
	key         string
	labels      map[string]string
	annotations map[string]string
	lastPost    time.Time
}

// New validates the configuration and applies defaults.
func New(cfg Config) (*Service, error) {
	if strings.TrimSpace(cfg.PrometheusURL) == "" {
		cfg.PrometheusURL = DefaultPrometheusURL
	}
	if strings.TrimSpace(cfg.AlertmanagerURL) == "" {
		cfg.AlertmanagerURL = DefaultAlertmanagerURL
	}
	if cfg.Interval == 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Window == 0 {
		cfg.Window = DefaultWindow
	}
	if cfg.Mode == "" {
		cfg.Mode = ModeShadow
	}
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	if len(cfg.Queries.Signals) == 0 && len(cfg.Queries.Families) == 0 {
		queries, err := wardbell.DefaultQueries()
		if err != nil {
			return nil, err
		}
		cfg.Queries = queries
	}
	if err := cfg.Queries.Validate(); err != nil {
		return nil, err
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: HTTPTimeout}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	verifier := cfg.Verifier
	if verifier == nil {
		verifier = NoopVerifier{}
	}
	return &Service{cfg: cfg, client: client, queries: cfg.Queries, now: now, verifier: verifier, familyRuns: make(map[string]int)}, nil
}

// Once runs one evaluation, prints nothing itself and posts nothing. It does
// not touch the dedup or resolve state. This is the dry-run.
func (s *Service) Once(ctx context.Context) (Decision, error) {
	ev := s.evaluateOnce(ctx)
	decision := Decision{Mode: string(s.cfg.Mode), Time: s.now().UTC().Format(time.RFC3339), DryRun: true}
	if ev.selfFailure {
		decision.Band = "self_failure"
		decision.TopFamily = "self"
		decision.SelfFailure = true
		decision.Action = "notify"
		return decision, nil
	}
	decision.Band = ev.output.Band
	decision.Score = ev.output.Score
	decision.Confidence = ev.output.Confidence
	decision.ConfidencePartial = ev.output.ConfidencePartial
	decision.Uncalibrated = ev.output.Uncalibrated
	decision.FloorApplied = ev.output.FloorApplied
	decision.FloorFamily = ev.output.FloorFamily
	if !ev.selfFailure {
		decision.DurationSeconds = ev.window.DurationSeconds
		decision.Samples = ev.window.Samples
	}
	decision.Families = wardbell.ContributingBreakdown(ev.window, ev.output)
	decision.Signals = traceSignals(ev.window, ev.output)
	decision.HistoryFailure = ev.historyFailure
	decision.TopFamily = topFamily(ev.output)
	switch decision.Band {
	case wardbell.BandIgnore:
		decision.Action = "ignore"
	case wardbell.BandGrey:
		action, verdict, failure := s.runVerifier(ctx, ev)
		decision.Action = action
		decision.Verifier = verdict
		decision.VerifierFailure = failure
	default:
		decision.Action = "notify"
	}
	return decision, nil
}

// Tick performs one serve tick: evaluate, apply dedup and resolve, and post to
// Alertmanager in shadow and active modes. Off mode posts nothing. Posting
// failures are reported on the decision and retried on the next tick.
func (s *Service) Tick(ctx context.Context) (Decision, error) {
	ev := s.evaluateServe(ctx)
	now := s.now()
	decision := Decision{Mode: string(s.cfg.Mode), Time: now.UTC().Format(time.RFC3339)}
	if ev.selfFailure {
		decision.Band = "self_failure"
		decision.TopFamily = "self"
		decision.SelfFailure = true
		if s.cfg.Mode == ModeOff {
			decision.Action = "none"
			return decision, nil
		}
		decision.Action = "notify"
		labels, annotations := selfFailureAlert()
		posted, deduplicated, postFailure := s.postOrDedup(ctx, now, "self_failure", labels, annotations)
		decision.Posted = posted
		decision.Deduplicated = deduplicated
		decision.PostFailure = postFailure
		return decision, nil
	}

	decision.Band = ev.output.Band
	decision.Score = ev.output.Score
	decision.Confidence = ev.output.Confidence
	decision.ConfidencePartial = ev.output.ConfidencePartial
	decision.DurationSeconds = ev.window.DurationSeconds
	decision.Samples = ev.window.Samples
	decision.Uncalibrated = ev.output.Uncalibrated
	decision.FloorApplied = ev.output.FloorApplied
	decision.Families = traceFamilies(ev.output)
	decision.Signals = traceSignals(ev.window, ev.output)
	decision.HistoryFailure = ev.historyFailure
	decision.TopFamily = topFamily(ev.output)

	// A history read error posts its own warning self-failure alert with the
	// same dedup and resolve behaviour; it is posted before any scoring alert.
	// A zero or empty history (N = 0) is not an error and posts nothing.
	s.handleHistoryAlert(ctx, now, ev.historyFailure)

	if decision.Band == wardbell.BandIgnore {
		decision.Action = "ignore"
		s.resolveIfNeeded(ctx, now, &decision)
		return decision, nil
	}
	// The facts are computed once per grey or send_direct tick, deduplicated
	// ticks included, and shared by the decision log and the mail.
	facts, factsFailed := s.identityFacts(ctx, ev.output)
	decision.IdentityFacts = decisionFacts(facts)
	decision.IdentityFactsFailure = factsFailed
	if s.cfg.Mode == ModeOff {
		decision.Action = "none"
		return decision, nil
	}
	if decision.Band == wardbell.BandGrey {
		action, verdict, failure := s.runVerifier(ctx, ev)
		decision.Action = action
		decision.Verifier = verdict
		decision.VerifierFailure = failure
	} else {
		decision.Action = "notify"
	}
	if decision.Action != "notify" {
		return decision, nil
	}

	key := decision.Band + "|" + decisiveFamily(ev.output)
	posted, deduplicated, resolved, postFailure := s.postNormalAlert(ctx, now, key, ev.window, ev.output, facts)
	decision.Posted = posted
	decision.Deduplicated = deduplicated
	decision.Resolved = resolved
	decision.PostFailure = postFailure
	if posted || deduplicated {
		s.state.ignoreStreak = 0
	}
	return decision, nil
}

// Serve evaluates immediately and then once per interval, printing one JSON
// decision line per tick, until the context is done.
func (s *Service) Serve(ctx context.Context, out io.Writer) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			decision, err := s.Tick(ctx)
			if err != nil {
				return err
			}
			line, err := json.Marshal(decision)
			if err != nil {
				return fmt.Errorf("encode decision: %w", err)
			}
			if _, err := out.Write(append(line, '\n')); err != nil {
				return fmt.Errorf("write decision: %w", err)
			}
			timer.Reset(s.cfg.Interval)
		}
	}
}

type evaluation struct {
	window         wardbell.Window
	output         wardbell.Output
	selfFailure    bool
	historyFailure bool
}

func (s *Service) evaluate(ctx context.Context) evaluation {
	window, historyFailure, err := s.collectWindow(ctx)
	if err != nil {
		return evaluation{selfFailure: true}
	}
	output, err := wardbell.Score(window)
	if err != nil {
		return evaluation{selfFailure: true}
	}
	return evaluation{window: window, output: output, historyFailure: historyFailure}
}

// evaluateOnce computes a stateless evaluation. It derives the nonzero run and
// data-point history from Prometheus; when that history is unavailable it uses
// the window fallbacks and marks confidence_partial.
func (s *Service) evaluateOnce(ctx context.Context) evaluation {
	window, historyFailure, err := s.collectWindow(ctx)
	if err != nil {
		return evaluation{selfFailure: true}
	}
	output, err := wardbell.Score(window)
	if err != nil {
		return evaluation{selfFailure: true}
	}
	partial := historyFailure
	s.applyOnceHistory(ctx, &window, output, &partial)
	window.ConfidencePartial = partial
	applyContributingWindowStats(&window, output)
	output, err = wardbell.Score(window)
	if err != nil {
		return evaluation{selfFailure: true}
	}
	return evaluation{window: window, output: output, historyFailure: historyFailure}
}

// evaluateServe scores a serve tick using in-memory nonzero runs and data
// tick counts. A self failure resets the run state so the next tick starts a
// new run.
func (s *Service) evaluateServe(ctx context.Context) evaluation {
	window, historyFailure, err := s.collectWindow(ctx)
	if err != nil {
		s.resetServeConfidence()
		return evaluation{selfFailure: true}
	}
	output, err := wardbell.Score(window)
	if err != nil {
		s.resetServeConfidence()
		return evaluation{selfFailure: true}
	}
	s.updateServeConfidence(&window, output, s.now())
	applyContributingWindowStats(&window, output)
	output, err = wardbell.Score(window)
	if err != nil {
		s.resetServeConfidence()
		return evaluation{selfFailure: true}
	}
	return evaluation{window: window, output: output, historyFailure: historyFailure}
}

// updateServeConfidence advances the in-memory run and data-tick state using
// the families that were nonzero on this tick.
func (s *Service) updateServeConfidence(window *wardbell.Window, output wardbell.Output, now time.Time) {
	cutoff := now.Add(-s.cfg.Window)
	kept := s.dataTicks[:0]
	for _, tick := range s.dataTicks {
		if !tick.Before(cutoff) {
			kept = append(kept, tick)
		}
	}
	s.dataTicks = append(kept, now)
	intervalSeconds := int(s.cfg.Interval / time.Second)
	if intervalSeconds < 1 {
		intervalSeconds = 1
	}
	durations := make(map[string]int, len(output.Families))
	samples := make(map[string]int, len(output.Families))
	for _, family := range output.Families {
		if family.X > 0 {
			s.familyRuns[family.ID]++
		} else {
			s.familyRuns[family.ID] = 0
		}
		durations[family.ID] = s.familyRuns[family.ID] * intervalSeconds
		samples[family.ID] = len(s.dataTicks)
	}
	window.FamilyDurationSeconds = durations
	window.FamilySamples = samples
}

func (s *Service) resetServeConfidence() {
	s.familyRuns = make(map[string]int)
	s.dataTicks = nil
}

// applyContributingWindowStats replaces the global duration and samples with
// the values from the decisive family only: the applied floor family, or the
// top family when no floor applied. The per-family maps override the window
// values when present. A decisive family with X <= 0 leaves both at zero.
func applyContributingWindowStats(window *wardbell.Window, output wardbell.Output) {
	fallbackDuration := window.DurationSeconds
	fallbackSamples := window.Samples
	window.DurationSeconds = 0
	window.Samples = 0
	decisive := decisiveFamily(output)
	for _, family := range output.Families {
		if family.ID != decisive || family.X <= 0 {
			continue
		}
		duration := fallbackDuration
		if value, ok := window.FamilyDurationSeconds[family.ID]; ok {
			duration = value
		}
		samples := fallbackSamples
		if value, ok := window.FamilySamples[family.ID]; ok {
			samples = value
		}
		window.DurationSeconds = duration
		window.Samples = samples
		return
	}
}

type rangePoint struct {
	Timestamp int64
	Value     float64
}

// applyOnceHistory derives each contributing family's current nonzero run and
// data-point count from Prometheus range history. A failed or empty range for
// any contributing family marks confidence_partial and falls back to the
// window's available values for that family.
func (s *Service) applyOnceHistory(ctx context.Context, window *wardbell.Window, output wardbell.Output, partial *bool) {
	token, err := windowToken(s.cfg.Window)
	if err != nil {
		*partial = true
		return
	}
	baselines := make(map[string]float64, len(window.Signals))
	for _, signal := range window.Signals {
		baselines[signal.ID] = signal.BaselineMedian
	}
	stepSeconds := int(s.cfg.Interval / time.Second)
	if stepSeconds < 1 {
		stepSeconds = 1
	}
	end := s.now().Truncate(time.Second)
	start := end.Add(-s.cfg.Window).Add(s.cfg.Interval)
	if !start.Before(end) {
		start = end.Add(-s.cfg.Window)
	}
	if window.FamilyDurationSeconds == nil {
		window.FamilyDurationSeconds = make(map[string]int, len(output.Families))
	}
	if window.FamilySamples == nil {
		window.FamilySamples = make(map[string]int, len(output.Families))
	}
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		nonzero := make(map[int64]bool)
		dataTimes := make(map[int64]bool)
		anyHistory := false
		historyComplete := true
		for _, id := range s.familySignals(family.ID) {
			template, ok := s.queries.Signals[id]
			if !ok {
				historyComplete = false
				continue
			}
			points, err := s.queryRange(ctx, wardbell.RenderQuery(template.Value, token), start, end, time.Duration(stepSeconds)*time.Second)
			if err != nil || len(points) == 0 {
				historyComplete = false
				continue
			}
			anyHistory = true
			baseline := baselines[id]
			for _, point := range points {
				dataTimes[point.Timestamp] = true
				if point.Value > baseline {
					nonzero[point.Timestamp] = true
				}
			}
		}
		if !anyHistory {
			*partial = true
			continue
		}
		if !historyComplete {
			*partial = true
		}
		run := 0
		timestamps := make([]int64, 0, len(dataTimes))
		for timestamp := range dataTimes {
			timestamps = append(timestamps, timestamp)
		}
		sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })
		for i := len(timestamps) - 1; i >= 0; i-- {
			if !nonzero[timestamps[i]] {
				break
			}
			run++
		}
		if len(timestamps) > 0 {
			window.FamilySamples[family.ID] = len(timestamps)
		}
		window.FamilyDurationSeconds[family.ID] = run * stepSeconds
	}
}

func (s *Service) familySignals(family string) []string {
	cfg, err := wardbell.DefaultConfig()
	if err != nil {
		return nil
	}
	return cfg.Families[family]
}

func (s *Service) collectWindow(ctx context.Context) (wardbell.Window, bool, error) {
	cfg, err := wardbell.DefaultConfig()
	if err != nil {
		return wardbell.Window{}, false, err
	}
	windows, err := baselineWindows(s.cfg.Window)
	if err != nil {
		return wardbell.Window{}, false, err
	}
	token, err := windowToken(s.cfg.Window)
	if err != nil {
		return wardbell.Window{}, false, err
	}
	// History is a calibration aid, not a hard dependency. If the history
	// query fails or returns nothing, use zero available windows so floor
	// signals fall back to the uncalibrated idf floor instead of silencing.
	// The history query is scoped to the validated OpenWard job label and the
	// job comes only from the embedded query config, never from the environment.
	historyFailure := false
	available := 0
	historyExpression := wardbell.RenderHistoryQuery(s.queries.History, token, s.queries.HistoryJob)
	if historyValue, historyErr := s.queryExpression(ctx, historyExpression); historyErr != nil {
		historyFailure = true
	} else if count, err := availableWindows(historyValue); err != nil {
		historyFailure = true
	} else {
		available = count
	}
	if available < windows {
		windows = available
	}
	peersInvolved := make(map[string]int, len(cfg.FamilyOrder))
	familySamples := make(map[string]int, len(cfg.FamilyOrder))
	samples := 0
	for _, family := range cfg.FamilyOrder {
		queries := s.queries.Families[family]
		peersValue, err := s.query(ctx, queries.PeersInvolved)
		if err != nil {
			return wardbell.Window{}, false, fmt.Errorf("family %q peers: %w", family, err)
		}
		peers, err := wholeNumber(peersValue)
		if err != nil {
			return wardbell.Window{}, false, fmt.Errorf("family %q peers: %w", family, err)
		}
		peersInvolved[family] = peers
		sampleValue, err := s.query(ctx, queries.Samples)
		if err != nil {
			return wardbell.Window{}, false, fmt.Errorf("family %q samples: %w", family, err)
		}
		sampleCount, err := wholeNumber(sampleValue)
		if err != nil {
			return wardbell.Window{}, false, fmt.Errorf("family %q samples: %w", family, err)
		}
		familySamples[family] = sampleCount
		if sampleCount > samples {
			samples = sampleCount
		}
	}

	signals := make([]wardbell.Signal, 0)
	for _, family := range cfg.FamilyOrder {
		for _, id := range cfg.Families[family] {
			queries := s.queries.Signals[id]
			value, err := s.query(ctx, queries.Value)
			if err != nil {
				return wardbell.Window{}, false, fmt.Errorf("signal %q value: %w", id, err)
			}
			baseline, err := s.query(ctx, queries.BaselineMedian)
			if err != nil {
				return wardbell.Window{}, false, fmt.Errorf("signal %q baseline_median: %w", id, err)
			}
			firesValue, err := s.query(ctx, queries.FiresInBaseline)
			if err != nil {
				return wardbell.Window{}, false, fmt.Errorf("signal %q fires_in_baseline: %w", id, err)
			}
			fires, err := wholeNumber(firesValue)
			if err != nil {
				return wardbell.Window{}, false, fmt.Errorf("signal %q fires_in_baseline: %w", id, err)
			}
			if fires > windows {
				return wardbell.Window{}, false, fmt.Errorf("signal %q fires %d exceeds baseline_windows %d", id, fires, windows)
			}
			signals = append(signals, wardbell.Signal{
				ID:              id,
				Value:           value,
				BaselineMedian:  baseline,
				FiresInBaseline: fires,
				BaselineWindows: windows,
			})
		}
	}

	now := s.now()
	return wardbell.Window{
		Minutes:         int(s.cfg.Window / time.Minute),
		Signals:         signals,
		PeersInvolved:   peersInvolved,
		FamilySamples:   familySamples,
		DurationSeconds: int(s.cfg.Window / time.Second),
		Samples:         samples,
		Context: wardbell.Context{
			MaintenanceWindow: s.maintenanceActive(now),
			// No per-family sleeping-laptop data source exists yet; the
			// service sends an empty map until one is added.
			SleepingLaptopPeersInvolved: map[string]int{},
			HourLocal:                   now.Hour(),
			Weekday:                     int(now.Weekday()),
		},
	}, historyFailure, nil
}

// maintenanceActive reports whether now is strictly before MaintenanceUntil.
// An empty, invalid (zero) or past end time means maintenance is off.
func (s *Service) maintenanceActive(now time.Time) bool {
	return !s.cfg.MaintenanceUntil.IsZero() && now.Before(s.cfg.MaintenanceUntil)
}

type promResponse struct {
	Status    string   `json:"status"`
	ErrorType string   `json:"errorType"`
	Error     string   `json:"error"`
	Warnings  []string `json:"warnings"`
	Infos     []string `json:"infos"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  []json.RawMessage `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

func (s *Service) query(ctx context.Context, template string) (float64, error) {
	token, err := windowToken(s.cfg.Window)
	if err != nil {
		return 0, err
	}
	return s.queryExpression(ctx, wardbell.RenderQuery(template, token))
}

func (s *Service) queryExpression(ctx context.Context, expression string) (float64, error) {
	endpoint := strings.TrimRight(s.cfg.PrometheusURL, "/") + "/api/v1/query?" + url.Values{"query": {expression}}.Encode()
	requestCtx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	response, err := s.client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		return 0, err
	}
	if len(body) > MaxResponseBytes {
		return 0, errors.New("prometheus response exceeds the size cap")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return 0, fmt.Errorf("prometheus status %d", response.StatusCode)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var decoded promResponse
	if err := decoder.Decode(&decoded); err != nil {
		return 0, fmt.Errorf("prometheus decode: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return 0, errors.New("prometheus response has trailing data")
	}
	if decoded.Status != "success" {
		return 0, fmt.Errorf("prometheus status %q", decoded.Status)
	}
	if decoded.Data.ResultType != "vector" {
		return 0, fmt.Errorf("prometheus result type %q is not vector", decoded.Data.ResultType)
	}
	switch len(decoded.Data.Result) {
	case 0:
		return 0, nil
	case 1:
	default:
		return 0, errors.New("prometheus query returned more than one series")
	}
	value := decoded.Data.Result[0].Value
	if len(value) != 2 {
		return 0, errors.New("prometheus sample is malformed")
	}
	var text string
	if err := json.Unmarshal(value[1], &text); err != nil {
		return 0, errors.New("prometheus sample value is not a string")
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, errors.New("prometheus sample value is not a number")
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, errors.New("prometheus sample value is NaN or infinite")
	}
	if number < 0 {
		return 0, errors.New("prometheus sample value is negative")
	}
	return number, nil
}

// queryRange reads one matrix series from the Prometheus range API. It is used
// only by the stateless once path to reconstruct the current nonzero run and
// the number of evaluation points with data.
func (s *Service) queryRange(ctx context.Context, expression string, start, end time.Time, step time.Duration) ([]rangePoint, error) {
	if step <= 0 {
		step = time.Second
	}
	values := url.Values{
		"query": {expression},
		"start": {strconv.FormatInt(start.Unix(), 10)},
		"end":   {strconv.FormatInt(end.Unix(), 10)},
		"step":  {strconv.FormatInt(int64(step/time.Second), 10)},
	}
	endpoint := strings.TrimRight(s.cfg.PrometheusURL, "/") + "/api/v1/query_range?" + values.Encode()
	requestCtx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxResponseBytes {
		return nil, errors.New("prometheus range response exceeds the size cap")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("prometheus status %d", response.StatusCode)
	}
	var decoded struct {
		Status    string   `json:"status"`
		ErrorType string   `json:"errorType"`
		Error     string   `json:"error"`
		Warnings  []string `json:"warnings"`
		Infos     []string `json:"infos"`
		Data      struct {
			ResultType string `json:"resultType"`
			Result     []struct {
				Metric map[string]string   `json:"metric"`
				Values [][]json.RawMessage `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("prometheus range decode: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("prometheus range response has trailing data")
	}
	if decoded.Status != "success" {
		return nil, fmt.Errorf("prometheus status %q", decoded.Status)
	}
	if decoded.Data.ResultType != "matrix" {
		return nil, fmt.Errorf("prometheus result type %q is not matrix", decoded.Data.ResultType)
	}
	if len(decoded.Data.Result) == 0 {
		return nil, nil
	}
	if len(decoded.Data.Result) > 1 {
		return nil, errors.New("prometheus range query returned more than one series")
	}
	points := make([]rangePoint, 0, len(decoded.Data.Result[0].Values))
	for _, sample := range decoded.Data.Result[0].Values {
		if len(sample) != 2 {
			return nil, errors.New("prometheus range sample is malformed")
		}
		var timestamp float64
		if err := json.Unmarshal(sample[0], &timestamp); err != nil {
			return nil, errors.New("prometheus range timestamp is not a number")
		}
		var text string
		if err := json.Unmarshal(sample[1], &text); err != nil {
			return nil, errors.New("prometheus range sample value is not a string")
		}
		number, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, errors.New("prometheus range sample value is not a number")
		}
		if math.IsNaN(number) || math.IsInf(number, 0) {
			continue
		}
		points = append(points, rangePoint{Timestamp: int64(timestamp), Value: number})
	}
	sort.Slice(points, func(i, j int) bool { return points[i].Timestamp < points[j].Timestamp })
	return points, nil
}

func wholeNumber(value float64) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0, errors.New("value must be a finite non-negative number")
	}
	if value > maxWholeNumber {
		return 0, errors.New("value is too large")
	}
	rounded := math.Round(value)
	if math.Abs(value-rounded) > 1e-9 {
		return 0, errors.New("value must be a whole number")
	}
	return int(rounded), nil
}

type alertPayload struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	EndsAt      string            `json:"endsAt,omitempty"`
}

func (s *Service) postAlert(ctx context.Context, labels, annotations map[string]string, endsAt *time.Time) error {
	payload := []alertPayload{{Labels: labels, Annotations: annotations}}
	if endsAt != nil {
		payload[0].EndsAt = endsAt.UTC().Format(time.RFC3339)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(s.cfg.AlertmanagerURL, "/") + "/api/v2/alerts"
	requestCtx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, MaxResponseBytes))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("alertmanager status %d", response.StatusCode)
	}
	return nil
}

func (s *Service) postOrDedup(ctx context.Context, now time.Time, key string, labels, annotations map[string]string) (posted, deduplicated, postFailure bool) {
	return s.postOrDedupSlot(ctx, now, key, labels, annotations, &s.state.active)
}

// postNormalAlert posts a normal scoring alert. When the active alert has a
// different key, it first resolves that previous alert with its stored labels
// and annotations and endsAt = now. A failed resolve is reported but does not
// block the new alert. The best-effort offender lookup runs only when the new
// alert is actually going to be posted, never for self-failure or
// history-failure alerts. An offender lookup error leaves the annotations
// unchanged and the alert is still posted. The facts were computed earlier in
// the tick; an empty list adds no annotation.
func (s *Service) postNormalAlert(ctx context.Context, now time.Time, key string, window wardbell.Window, output wardbell.Output, facts []peerFact) (posted, deduplicated, resolved, postFailure bool) {
	if dedupAlert(s.state.active, now, key) {
		return false, true, false, false
	}
	if s.state.active != nil && s.state.active.key != key {
		endsAt := now
		if err := s.postAlert(ctx, s.state.active.labels, s.state.active.annotations, &endsAt); err != nil {
			postFailure = true
		} else {
			resolved = true
			s.state.active = nil
		}
	}
	labels, annotations := normalAlert(window, output)
	if offenders := s.offenderAnnotation(ctx, output); offenders != "" {
		annotations["offenders"] = offenders
	}
	if text := formatFacts(facts); text != "" {
		annotations["facts"] = text
	}
	posted, deduplicated, newPostFailure := s.postOrDedupSlot(ctx, now, key, labels, annotations, &s.state.active)
	return posted, deduplicated, resolved, postFailure || newPostFailure
}

func dedupAlert(slot *activeAlert, now time.Time, key string) bool {
	return slot != nil && slot.key == key && now.Sub(slot.lastPost) < PlaceholderDedupWindow
}

func (s *Service) postOrDedupSlot(ctx context.Context, now time.Time, key string, labels, annotations map[string]string, slot **activeAlert) (posted, deduplicated, postFailure bool) {
	if dedupAlert(*slot, now, key) {
		return false, true, false
	}
	firingEndsAt := now.Add(PlaceholderFiringTTL)
	if err := s.postAlert(ctx, labels, annotations, &firingEndsAt); err != nil {
		return false, false, true
	}
	*slot = &activeAlert{key: key, labels: labels, annotations: annotations, lastPost: now}
	if slot == &s.state.active {
		s.state.ignoreStreak = 0
	}
	return true, false, false
}

// handleHistoryAlert posts a warning self-failure alert while the baseline
// history query fails, deduplicated over the same placeholder window as the
// other self-failure alert. When the history query succeeds again the alert is
// resolved with endsAt; a successful query with N = 0 is not a failure.
func (s *Service) handleHistoryAlert(ctx context.Context, now time.Time, historyFailed bool) {
	if s.cfg.Mode == ModeOff {
		s.state.history = nil
		return
	}
	if historyFailed {
		labels, annotations := historyFailureAlert()
		_, _, _ = s.postOrDedupSlot(ctx, now, "history_failure", labels, annotations, &s.state.history)
		return
	}
	if s.state.history == nil {
		return
	}
	endsAt := now
	if err := s.postAlert(ctx, s.state.history.labels, s.state.history.annotations, &endsAt); err != nil {
		return
	}
	s.state.history = nil
}

func (s *Service) resolveIfNeeded(ctx context.Context, now time.Time, decision *Decision) {
	s.state.ignoreStreak++
	if s.state.ignoreStreak < PlaceholderResolveTicks || s.state.active == nil {
		return
	}
	if s.cfg.Mode == ModeOff {
		s.state.active = nil
		return
	}
	endsAt := now
	if err := s.postAlert(ctx, s.state.active.labels, s.state.active.annotations, &endsAt); err != nil {
		decision.PostFailure = true
		return
	}
	s.state.active = nil
	decision.Resolved = true
}

func (s *Service) runVerifier(ctx context.Context, ev evaluation) (string, *wardbell.VerifierOutput, string) {
	verifyCtx, cancel := context.WithTimeout(ctx, HTTPTimeout)
	defer cancel()
	raw, err := s.verifier.Verify(verifyCtx, ev.window, ev.output)
	timedOut := verifyCtx.Err() == context.DeadlineExceeded
	decider := wardbell.Decider{
		Band:         ev.output.Band,
		FloorApplied: ev.output.FloorApplied,
		Shadow:       s.cfg.Mode != ModeActive,
	}
	decision := decider.Decide(raw, err, timedOut)
	return string(decision.Action), decision.Verdict, decision.Failure
}

// traceFamilies renders the compact active-family list for the decision log.
// ID and nested signals are omitted by their json tags; the dry-run JSON keeps
// the existing id/x/score/signals shape through ContributingBreakdown.
func traceFamilies(output wardbell.Output) []wardbell.FamilyBreakdown {
	families := make([]wardbell.FamilyBreakdown, 0, len(output.Families))
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		families = append(families, wardbell.FamilyBreakdown{Name: family.ID, X: family.X, Score: family.Score})
	}
	return families
}

// traceSignals flattens the contributing breakdown to active signal IDs with
// x > 0. Repeated observations of one signal ID are summed into x_s, matching
// the scorer's x_s, and the first observation supplies the displayed values.
func traceSignals(window wardbell.Window, output wardbell.Output) []DecisionSignal {
	signals := make([]DecisionSignal, 0)
	index := make(map[string]int)
	for _, family := range wardbell.ContributingBreakdown(window, output) {
		for _, signal := range family.Signals {
			x := signal.X
			if x <= 0 {
				x = signal.IDFNorm * signal.Intensity
			}
			if x <= 0 {
				continue
			}
			key := family.ID + "\x00" + signal.ID
			if position, ok := index[key]; ok {
				signals[position].X += x
				continue
			}
			index[key] = len(signals)
			signals = append(signals, DecisionSignal{
				Name:           signal.ID,
				Family:         family.ID,
				Value:          signal.Value,
				BaselineMedian: signal.BaselineMedian,
				Intensity:      signal.Intensity,
				IDFNorm:        signal.IDFNorm,
				X:              x,
			})
		}
	}
	return signals
}

func decisiveFamily(output wardbell.Output) string {
	if output.FloorApplied && output.FloorFamily != "" {
		return output.FloorFamily
	}
	return topFamily(output)
}

func topFamily(output wardbell.Output) string {
	best := ""
	bestScore := -1.0
	for _, family := range output.Families {
		if family.Score > bestScore {
			best = family.ID
			bestScore = family.Score
		}
	}
	return best
}

func topFamilyScores(output wardbell.Output, limit int) string {
	families := make([]wardbell.FamilyScore, 0, len(output.Families))
	for _, family := range output.Families {
		if family.Score > 0 {
			families = append(families, family)
		}
	}
	sort.SliceStable(families, func(i, j int) bool { return families[i].Score > families[j].Score })
	if len(families) > limit {
		families = families[:limit]
	}
	parts := make([]string, 0, len(families))
	for _, family := range families {
		parts = append(parts, fmt.Sprintf("%s=%.2f", family.ID, family.Score))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ",")
}

// peerRefs lists peer refs only for families that actually contributed to
// the score, instead of every active peer in PeersInvolved.
func peerRefs(window wardbell.Window, output wardbell.Output) string {
	peers := 0
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		if count := window.PeersInvolved[family.ID]; count > peers {
			peers = count
		}
	}
	parts := make([]string, 0, peers)
	for i := 1; i <= peers; i++ {
		parts = append(parts, fmt.Sprintf("p%d", i))
	}
	return strings.Join(parts, ",")
}

func severityFor(band string) string {
	if band == wardbell.BandSendDirect {
		return "critical"
	}
	return "warning"
}

func normalAlert(window wardbell.Window, output wardbell.Output) (map[string]string, map[string]string) {
	labels := map[string]string{
		"alertname": "Wardbell",
		"severity":  severityFor(output.Band),
		"family":    decisiveFamily(output),
		"band":      output.Band,
	}
	annotations := map[string]string{
		"score":            strconv.FormatFloat(output.Score, 'f', 2, 64),
		"confidence":       strconv.FormatFloat(output.Confidence, 'f', 2, 64),
		"uncalibrated":     strconv.FormatBool(output.Uncalibrated),
		"families":         topFamilyScores(output, PlaceholderTopFamilies),
		"peers":            peerRefs(window, output),
		"duration_seconds": strconv.Itoa(window.DurationSeconds),
		"samples":          strconv.Itoa(window.Samples),
		"summary":          wardbell.SummaryFromScore(window, output),
	}
	if output.ConfidencePartial {
		annotations["confidence_partial"] = "true"
	}
	return labels, annotations
}

func historyFailureAlert() (map[string]string, map[string]string) {
	labels := map[string]string{
		"alertname": "WardbellSelfFailure",
		"severity":  "warning",
		"family":    "history",
		"band":      "fail_open",
	}
	annotations := map[string]string{
		"fail_open":       "1",
		"history_failure": "1",
		"summary":         "wardbell history failure; fail_open=1",
	}
	return labels, annotations
}

func selfFailureAlert() (map[string]string, map[string]string) {
	labels := map[string]string{
		"alertname": "WardbellSelfFailure",
		"severity":  "warning",
		"family":    "self",
		"band":      "fail_open",
	}
	annotations := map[string]string{
		"fail_open": "1",
		"summary":   "wardbell self failure; fail_open=1",
	}
	return labels, annotations
}
