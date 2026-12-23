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
	"unicode"
	"unicode/utf8"

	"openward/src/wardbell"
)

const (
	// offenderQueryTimeout bounds the whole best-effort offender lookup. The
	// alert is posted without the annotation if this budget is exceeded.
	offenderQueryTimeout = 1 * time.Second
	// maxOffendersPerFamily is the annotation cap per family.
	maxOffendersPerFamily = 3
	// maxOffendersRunes is the annotation cap in characters.
	maxOffendersRunes = 300
	// PlaceholderOffenderMinFamilyScore is the placeholder minimum family
	// score for an identity or data_movement offender lookup when no floor
	// applies. When a floor applies, only the family that owns the floor is
	// eligible, regardless of its score.
	PlaceholderOffenderMinFamilyScore = 1.0
)

type offenderSample struct {
	labels    map[string]string
	value     float64
	timestamp float64
}

type offenderEndpoint struct {
	zone       string
	deviceType string
	endpoint   string
	timestamp  float64
}

type offender struct {
	peer       string
	zone       string
	deviceType string
	endpoint   string
	value      float64
}

// offenderFamilyEligible reports whether a family may be attributed to peers:
// the band is grey or send_direct and, when a floor applies, the family owns
// the floor; otherwise its score reaches PlaceholderOffenderMinFamilyScore. The
// offenders annotation and the identity facts share this rule.
func offenderFamilyEligible(output wardbell.Output, id string) bool {
	if output.Band != wardbell.BandGrey && output.Band != wardbell.BandSendDirect {
		return false
	}
	for _, family := range output.Families {
		if family.ID != id {
			continue
		}
		if output.FloorApplied {
			return output.FloorFamily == id
		}
		return family.Score >= PlaceholderOffenderMinFamilyScore
	}
	return false
}

// offenderAnnotation builds the best-effort "offenders" annotation for a
// normal grey or send_direct alert. It returns an empty string on any error or
// timeout; callers must post the alert without the annotation in that case.
// Names and endpoints are used only for the Alertmanager notification and are
// never stored in the decision log, traces or verifier input.
func (s *Service) offenderAnnotation(ctx context.Context, output wardbell.Output) string {
	identityActive := offenderFamilyEligible(output, "identity")
	dataMovementActive := offenderFamilyEligible(output, "data_movement")
	if !identityActive && !dataMovementActive {
		return ""
	}

	queryCtx, cancel := context.WithTimeout(ctx, offenderQueryTimeout)
	defer cancel()

	endpointSamples, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityEndpoints)
	if err != nil {
		return ""
	}
	endpoints := offenderEndpoints(endpointSamples)

	var identity, dataMovement []offender
	if identityActive {
		samples, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityPeers)
		if err != nil {
			return ""
		}
		identity = buildOffenders(samples, endpoints, "identity")
	}
	if dataMovementActive {
		samples, err := s.offenderVector(queryCtx, s.queries.Offenders.DataMovementPeers)
		if err != nil {
			return ""
		}
		dataMovement = buildOffenders(samples, endpoints, "data_movement")
	}
	annotation := formatOffenders(identity, dataMovement)
	if utf8.RuneCountInString(annotation) > maxOffendersRunes {
		annotation = string([]rune(annotation)[:maxOffendersRunes])
	}
	return annotation
}

// offenderVector runs one instant vector query and decodes labels and values.
// It deliberately uses the same response validation and size cap as the
// scoring queries, but its errors are never logged by the caller.
func (s *Service) offenderVector(ctx context.Context, template string) ([]offenderSample, error) {
	token, err := windowToken(s.cfg.Window)
	if err != nil {
		return nil, err
	}
	expression := wardbell.RenderQuery(template, token)
	endpoint := strings.TrimRight(s.cfg.PrometheusURL, "/") + "/api/v1/query?" + url.Values{"query": {expression}}.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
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
		return nil, errors.New("prometheus response exceeds the size cap")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("prometheus status %d", response.StatusCode)
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	var decoded promResponse
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("prometheus decode: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("prometheus response has trailing data")
	}
	if decoded.Status != "success" {
		return nil, fmt.Errorf("prometheus status %q", decoded.Status)
	}
	if decoded.Data.ResultType != "vector" {
		return nil, fmt.Errorf("prometheus result type %q is not vector", decoded.Data.ResultType)
	}
	samples := make([]offenderSample, 0, len(decoded.Data.Result))
	for _, result := range decoded.Data.Result {
		if len(result.Value) != 2 {
			return nil, errors.New("prometheus sample has an unexpected shape")
		}
		timestamp, err := promTimestamp(result.Value[0])
		if err != nil {
			return nil, err
		}
		var valueText string
		if err := json.Unmarshal(result.Value[1], &valueText); err != nil {
			return nil, fmt.Errorf("prometheus sample value: %w", err)
		}
		value, err := strconv.ParseFloat(valueText, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("prometheus sample value is not finite")
		}
		samples = append(samples, offenderSample{labels: result.Metric, value: value, timestamp: timestamp})
	}
	return samples, nil
}

func promTimestamp(raw json.RawMessage) (float64, error) {
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return 0, errors.New("prometheus sample timestamp is not finite")
		}
		return number, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, fmt.Errorf("prometheus sample timestamp: %w", err)
	}
	number, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, errors.New("prometheus sample timestamp is not finite")
	}
	return number, nil
}

// offenderEndpoints maps each peer to its current endpoint row. When more than
// one endpoint series is present for a peer, the latest sample wins; ties keep
// the first response row.
func offenderEndpoints(samples []offenderSample) map[string]offenderEndpoint {
	endpoints := make(map[string]offenderEndpoint, len(samples))
	for _, sample := range samples {
		peer := cleanOffenderText(sample.labels["peer"])
		if peer == "" {
			continue
		}
		current, ok := endpoints[peer]
		if ok && sample.timestamp <= current.timestamp {
			continue
		}
		endpoints[peer] = offenderEndpoint{
			zone:       cleanOffenderText(sample.labels["zone"]),
			deviceType: cleanOffenderText(sample.labels["device_type"]),
			endpoint:   cleanOffenderText(sample.labels["endpoint"]),
			timestamp:  sample.timestamp,
		}
	}
	return endpoints
}

// buildOffenders turns one family's vector into at most three unique peers,
// ordered by descending value with a stable peer-name tie break.
func buildOffenders(samples []offenderSample, endpoints map[string]offenderEndpoint, family string) []offender {
	byPeer := make(map[string]offender, len(samples))
	for _, sample := range samples {
		if sample.value <= 0 {
			continue
		}
		peer := cleanOffenderText(sample.labels["peer"])
		if peer == "" {
			continue
		}
		info := endpoints[peer]
		if family == "identity" && info.endpoint == "" {
			continue
		}
		zone := cleanOffenderText(sample.labels["zone"])
		if zone == "" {
			zone = info.zone
		}
		if zone == "" {
			zone = "unknown"
		}
		deviceType := info.deviceType
		if deviceType == "" {
			deviceType = cleanOffenderText(sample.labels["device_type"])
		}
		if deviceType == "" {
			deviceType = "unknown"
		}
		candidate := offender{
			peer:       peer,
			zone:       zone,
			deviceType: deviceType,
			endpoint:   info.endpoint,
			value:      sample.value,
		}
		if existing, ok := byPeer[peer]; !ok || candidate.value > existing.value {
			byPeer[peer] = candidate
		}
	}
	offenders := make([]offender, 0, len(byPeer))
	for _, entry := range byPeer {
		offenders = append(offenders, entry)
	}
	sort.SliceStable(offenders, func(i, j int) bool {
		if offenders[i].value != offenders[j].value {
			return offenders[i].value > offenders[j].value
		}
		return offenders[i].peer < offenders[j].peer
	})
	if len(offenders) > maxOffendersPerFamily {
		offenders = offenders[:maxOffendersPerFamily]
	}
	return offenders
}

// formatOffenders renders one line of at most 300 characters. Every field is
// cleaned of line breaks and control characters before it is joined.
func formatOffenders(identity, dataMovement []offender) string {
	if len(identity) > maxOffendersPerFamily {
		identity = identity[:maxOffendersPerFamily]
	}
	if len(dataMovement) > maxOffendersPerFamily {
		dataMovement = dataMovement[:maxOffendersPerFamily]
	}
	parts := make([]string, 0, 2)
	if len(identity) > 0 {
		entries := make([]string, 0, len(identity))
		for _, entry := range identity {
			entries = append(entries, fmt.Sprintf("%s (%s, %s, %s)", entry.peer, entry.zone, entry.deviceType, entry.endpoint))
		}
		parts = append(parts, "identity: "+strings.Join(entries, "; "))
	}
	if len(dataMovement) > 0 {
		entries := make([]string, 0, len(dataMovement))
		for _, entry := range dataMovement {
			entries = append(entries, fmt.Sprintf("%s (%s, %s)", entry.peer, entry.zone, entry.deviceType))
		}
		parts = append(parts, "data_movement: "+strings.Join(entries, "; "))
	}
	return cleanOffenderText(strings.Join(parts, "; "))
}

// cleanOffenderText removes line breaks and control or format characters so
// the annotation stays on one line.
func cleanOffenderText(value string) string {
	return strings.Map(func(r rune) rune {
		if r == '\u2028' || r == '\u2029' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, value)
}
