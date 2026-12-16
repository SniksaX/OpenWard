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
	Mode            string                   `json:"mode"`
	DryRun          bool                     `json:"dry_run,omitempty"`
	Band            string                   `json:"band"`
	Score           float64                  `json:"score"`
	Confidence      float64                  `json:"confidence"`
	Uncalibrated    bool                     `json:"uncalibrated"`
	FloorApplied    bool                     `json:"floor_applied"`
	FloorFamily     string                   `json:"floor_family,omitempty"`
	Families        []DryRunFamily           `json:"families,omitempty"`
	HistoryFailure  bool                     `json:"history_failure,omitempty"`
	TopFamily       string                   `json:"top_family"`
	Action          string                   `json:"action"`
	Verifier        *wardbell.VerifierOutput `json:"verifier,omitempty"`
	VerifierFailure string                   `json:"verifier_failure,omitempty"`
	SelfFailure     bool                     `json:"self_failure,omitempty"`
	Posted          bool                     `json:"posted"`
	Deduplicated    bool                     `json:"deduplicated,omitempty"`
	Resolved        bool                     `json:"resolved,omitempty"`
	PostFailure     bool                     `json:"post_failure,omitempty"`
}

// DryRunFamily is one contributing family in the JSON printed by "once".
type DryRunFamily struct {
	ID      string         `json:"id"`
	X       float64        `json:"x"`
	Score   float64        `json:"score"`
	Signals []DryRunSignal `json:"signals"`
}

// DryRunSignal is one contributing signal observation in the JSON printed by
// "once". It carries only IDs and numbers, never a peer name or IP.
type DryRunSignal struct {
	ID             string  `json:"id"`
	Value          float64 `json:"value"`
	BaselineMedian float64 `json:"baseline_median"`
	Idf            float64 `json:"idf"`
	Intensity      float64 `json:"intensity"`
	IDFNorm        float64 `json:"idf_norm"`
	Group          string  `json:"group"`
}

// Service is one Wardbell gate instance.
type Service struct {
	cfg      Config
	client   *http.Client
	queries  wardbell.QueryConfig
	now      func() time.Time
	verifier Verifier
	state    alertState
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
	return &Service{cfg: cfg, client: client, queries: cfg.Queries, now: now, verifier: verifier}, nil
}

// Once runs one evaluation, prints nothing itself and posts nothing. It does
// not touch the dedup or resolve state. This is the dry-run.
func (s *Service) Once(ctx context.Context) (Decision, error) {
	ev := s.evaluate(ctx)
	decision := Decision{Mode: string(s.cfg.Mode), DryRun: true}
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
	decision.Uncalibrated = ev.output.Uncalibrated
	decision.FloorApplied = ev.output.FloorApplied
	decision.FloorFamily = ev.output.FloorFamily
	decision.Families = contributingFamilies(ev.window, ev.output)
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
	ev := s.evaluate(ctx)
	now := s.now()
	decision := Decision{Mode: string(s.cfg.Mode)}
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
	decision.Uncalibrated = ev.output.Uncalibrated
	decision.FloorApplied = ev.output.FloorApplied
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

	labels, annotations := normalAlert(ev.window, ev.output)
	key := decision.Band + "|" + decision.TopFamily
	posted, deduplicated, postFailure := s.postOrDedup(ctx, now, key, labels, annotations)
	decision.Posted = posted
	decision.Deduplicated = deduplicated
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

func (s *Service) postOrDedupSlot(ctx context.Context, now time.Time, key string, labels, annotations map[string]string, slot **activeAlert) (posted, deduplicated, postFailure bool) {
	if *slot != nil && (*slot).key == key && now.Sub((*slot).lastPost) < PlaceholderDedupWindow {
		return false, true, false
	}
	if err := s.postAlert(ctx, labels, annotations, nil); err != nil {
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

// contributingFamilies lists the families and observations that actually
// contributed to the score: families with x > 0 and signals with a positive
// idf_norm * intensity. Raw observations are paired with scored signals in the
// scorer's deterministic order.
func contributingFamilies(window wardbell.Window, output wardbell.Output) []DryRunFamily {
	observations := wardbell.SortedObservations(window)
	families := make([]DryRunFamily, 0, len(output.Families))
	for _, family := range output.Families {
		if family.X <= 0 {
			continue
		}
		entry := DryRunFamily{ID: family.ID, X: family.X, Score: family.Score}
		index := make(map[string]int, len(family.Signals))
		for _, scored := range family.Signals {
			raws := observations[scored.ID]
			position := index[scored.ID]
			raw := wardbell.Signal{}
			if position < len(raws) {
				raw = raws[position]
				index[scored.ID] = position + 1
			}
			if scored.IDFNorm*scored.Intensity <= 0 {
				continue
			}
			entry.Signals = append(entry.Signals, DryRunSignal{
				ID:             scored.ID,
				Value:          raw.Value,
				BaselineMedian: raw.BaselineMedian,
				Idf:            scored.Idf,
				Intensity:      scored.Intensity,
				IDFNorm:        scored.IDFNorm,
				Group:          scored.Group,
			})
		}
		if len(entry.Signals) == 0 {
			continue
		}
		families = append(families, entry)
	}
	return families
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
	families := append([]wardbell.FamilyScore(nil), output.Families...)
	sort.SliceStable(families, func(i, j int) bool { return families[i].Score > families[j].Score })
	if len(families) > limit {
		families = families[:limit]
	}
	parts := make([]string, 0, len(families))
	for _, family := range families {
		parts = append(parts, fmt.Sprintf("%s=%.2f", family.ID, family.Score))
	}
	return strings.Join(parts, ",")
}

func peerRefs(window wardbell.Window) string {
	peers := 0
	for _, count := range window.PeersInvolved {
		if count > peers {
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
		"family":    topFamily(output),
		"band":      output.Band,
	}
	annotations := map[string]string{
		"score":        strconv.FormatFloat(output.Score, 'f', 2, 64),
		"confidence":   strconv.FormatFloat(output.Confidence, 'f', 2, 64),
		"uncalibrated": strconv.FormatBool(output.Uncalibrated),
		"families":     topFamilyScores(output, PlaceholderTopFamilies),
		"peers":        peerRefs(window),
		"summary":      wardbell.SummaryFromScore(window, output),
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
