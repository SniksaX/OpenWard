package service

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"openward/src/types"
	"openward/src/wardbell"
)

const (
	// identityFactsTimeout bounds the whole best-effort identity facts lookup.
	// It is separate from offenderQueryTimeout.
	identityFactsTimeout = 2 * time.Second
	// PlaceholderNetworkPrefixIPv4 and PlaceholderNetworkPrefixIPv6 are the
	// placeholder prefix lengths used as a rough proxy for "same network".
	PlaceholderNetworkPrefixIPv4 = 16
	PlaceholderNetworkPrefixIPv6 = 32
)

// IdentityFact is the decision log form of the facts for one identity offender.
// It carries closed names, booleans and counts only, never a peer name, IP,
// port or prefix.
type IdentityFact struct {
	Zone             string `json:"zone"`
	DeviceType       string `json:"device_type"`
	HistoryAvailable bool   `json:"history_available"`
	KnownIP          bool   `json:"known_ip"`
	KnownNetwork     bool   `json:"known_network"`
	KnownPort        bool   `json:"known_port"`
	IPs7d            int    `json:"ips_7d"`
	Flaps            int    `json:"flaps"`
}

// peerFact keeps the peer name next to its facts for the Alertmanager mail
// only. It must never be stored on a Decision.
type peerFact struct {
	peer string
	fact IdentityFact
}

// identityFacts computes the facts for the identity offenders from Prometheus
// history. The facts are informative: they are read after scoring and never
// change it. Any error or timeout returns no facts and failed = true; the raw
// error is dropped because it can contain a query or an address.
func (s *Service) identityFacts(ctx context.Context, output wardbell.Output) (facts []peerFact, failed bool) {
	if !offenderFamilyEligible(output, "identity") {
		return nil, false
	}
	queryCtx, cancel := context.WithTimeout(ctx, identityFactsTimeout)
	defer cancel()

	endpointSamples, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityEndpoints)
	if err != nil {
		return nil, true
	}
	peerSamples, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityPeers)
	if err != nil {
		return nil, true
	}
	offenders := buildOffenders(peerSamples, offenderEndpoints(endpointSamples), "identity")
	if len(offenders) == 0 {
		return nil, false
	}
	history, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityEndpointHistory)
	if err != nil {
		return nil, true
	}
	flaps, err := s.offenderVector(queryCtx, s.queries.Offenders.IdentityEndpointFlaps)
	if err != nil {
		return nil, true
	}
	return buildFacts(offenders, history, flaps), false
}

// buildFacts compares the current endpoint of each offender with its prior
// endpoints. Unparsable history rows are skipped, and a peer whose current
// endpoint does not parse has no facts.
func buildFacts(offenders []offender, history, flaps []offenderSample) []peerFact {
	prior := make(map[string][]netip.AddrPort, len(offenders))
	for _, sample := range history {
		endpoint, ok := parseEndpoint(sample.labels["endpoint"])
		if !ok {
			continue
		}
		peer := cleanOffenderText(sample.labels["peer"])
		prior[peer] = append(prior[peer], endpoint)
	}
	flapsByPeer := make(map[string]float64, len(flaps))
	for _, sample := range flaps {
		flapsByPeer[cleanOffenderText(sample.labels["peer"])] += sample.value
	}

	facts := make([]peerFact, 0, len(offenders))
	for _, entry := range offenders {
		current, ok := parseEndpoint(entry.endpoint)
		if !ok {
			continue
		}
		fact := IdentityFact{
			Zone:             closedZone(entry.zone),
			DeviceType:       closedDeviceType(entry.deviceType),
			HistoryAvailable: len(prior[entry.peer]) > 0,
			Flaps:            int(math.Round(math.Min(math.Max(flapsByPeer[entry.peer], 0), maxWholeNumber))),
		}
		network := networkPrefix(current.Addr())
		ips := map[netip.Addr]struct{}{current.Addr(): {}}
		for _, endpoint := range prior[entry.peer] {
			ips[endpoint.Addr()] = struct{}{}
			fact.KnownIP = fact.KnownIP || endpoint.Addr() == current.Addr()
			fact.KnownNetwork = fact.KnownNetwork || network.Contains(endpoint.Addr())
			fact.KnownPort = fact.KnownPort || endpoint.Port() == current.Port()
		}
		fact.IPs7d = len(ips)
		facts = append(facts, peerFact{peer: entry.peer, fact: fact})
	}
	return facts
}

// parseEndpoint parses ip:port or [ipv6]:port. IPv4-mapped IPv6 addresses are
// unmapped so both spellings of one address compare equal.
func parseEndpoint(raw string) (netip.AddrPort, bool) {
	parsed, err := netip.ParseAddrPort(cleanOffenderText(raw))
	if err != nil {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(parsed.Addr().Unmap().WithZone(""), parsed.Port()), true
}

func networkPrefix(addr netip.Addr) netip.Prefix {
	bits := PlaceholderNetworkPrefixIPv6
	if addr.Is4() {
		bits = PlaceholderNetworkPrefixIPv4
	}
	return netip.PrefixFrom(addr, bits).Masked()
}

func closedZone(zone string) string {
	if types.ValidNetworkRole(types.NetworkRole(zone)) {
		return zone
	}
	return "unknown"
}

func closedDeviceType(deviceType string) string {
	if types.ValidDeviceType(types.DeviceType(deviceType)) {
		return deviceType
	}
	return "unknown"
}

// decisionFacts drops the peer names for the decision log.
func decisionFacts(facts []peerFact) []IdentityFact {
	if len(facts) == 0 {
		return nil
	}
	out := make([]IdentityFact, 0, len(facts))
	for _, entry := range facts {
		out = append(out, entry.fact)
	}
	return out
}

// formatFacts renders the "facts" mail annotation: one line with the same
// cleaning and character cap as the offenders annotation. It states facts only
// and never a verdict.
func formatFacts(facts []peerFact) string {
	entries := make([]string, 0, len(facts))
	for _, entry := range facts {
		familiarity := "no history"
		if entry.fact.HistoryAvailable {
			familiarity = knownOrNew(entry.fact.KnownNetwork) + " network, " + knownOrNew(entry.fact.KnownPort) + " port"
		}
		entries = append(entries, fmt.Sprintf("%s: %s, %d IPs in 7 days, %d flaps", entry.peer, familiarity, entry.fact.IPs7d, entry.fact.Flaps))
	}
	text := cleanOffenderText(strings.Join(entries, "; "))
	if utf8.RuneCountInString(text) > maxOffendersRunes {
		text = string([]rune(text)[:maxOffendersRunes])
	}
	return text
}

func knownOrNew(known bool) string {
	if known {
		return "known"
	}
	return "new"
}
