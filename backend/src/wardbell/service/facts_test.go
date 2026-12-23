package service

import (
	"testing"
)

func historyRow(peer, endpoint string) offenderSample {
	return offenderSample{labels: map[string]string{"peer": peer, "endpoint": endpoint}, value: 1}
}

func TestBuildFacts(t *testing.T) {
	tests := []struct {
		name    string
		current string
		history []string
		flaps   []float64
		want    IdentityFact
	}{
		{
			name:    "same /16 and same port",
			current: "198.51.100.9:51820",
			history: []string{"198.51.100.1:51820", "198.51.100.2:40000", "198.51.100.2:40001", "203.0.113.5:40000"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 4},
		},
		{
			name:    "different /16 and new port",
			current: "203.0.113.9:40000",
			history: []string{"198.51.100.1:51820"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "no history",
			current: "203.0.113.9:40000",
			want:    IdentityFact{IPs7d: 1},
		},
		{
			name:    "IP already seen on another port",
			current: "198.51.100.1:40000",
			history: []string{"198.51.100.1:51820", "198.51.100.2:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownIP: true, KnownNetwork: true, IPs7d: 2},
		},
		{
			name:    "IPv6 same /32",
			current: "[2001:db8:1::1]:51820",
			history: []string{"[2001:db8:ffff::2]:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 2},
		},
		{
			// 3fff::/20 is the second IPv6 documentation range (RFC 9637).
			name:    "IPv6 different /32",
			current: "[2001:db8:1::1]:51820",
			history: []string{"[3fff:1::1]:40000"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "IPv6 never matches an IPv4 network",
			current: "[2001:db8::1]:51820",
			history: []string{"198.51.100.1:40000"},
			want:    IdentityFact{HistoryAvailable: true, IPs7d: 2},
		},
		{
			name:    "IPv4-mapped IPv6 equals the IPv4 address",
			current: "[::ffff:198.51.100.1]:51820",
			history: []string{"198.51.100.1:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownIP: true, KnownNetwork: true, KnownPort: true, IPs7d: 1},
		},
		{
			name:    "unparsable rows are skipped",
			current: "198.51.100.1:51820",
			history: []string{"", "not-an-endpoint", "198.51.100.1", "198.51.100.2:51820"},
			want:    IdentityFact{HistoryAvailable: true, KnownNetwork: true, KnownPort: true, IPs7d: 2},
		},
		{
			name:    "only unparsable rows is no history",
			current: "198.51.100.1:51820",
			history: []string{"not-an-endpoint"},
			want:    IdentityFact{IPs7d: 1},
		},
		{
			name:    "flaps are rounded",
			current: "198.51.100.1:51820",
			flaps:   []float64{2.13},
			want:    IdentityFact{IPs7d: 1, Flaps: 2},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Another peer's history and flaps must never leak into these facts.
			history := []offenderSample{historyRow("other", tc.current)}
			for _, endpoint := range tc.history {
				history = append(history, historyRow("desk-one", endpoint))
			}
			flaps := []offenderSample{{labels: map[string]string{"peer": "other"}, value: 7}}
			for _, value := range tc.flaps {
				flaps = append(flaps, offenderSample{labels: map[string]string{"peer": "desk-one"}, value: value})
			}
			want := tc.want
			want.Zone, want.DeviceType = "admin", "desktop"
			facts := buildFacts([]offender{{peer: "desk-one", zone: "admin", deviceType: "desktop", endpoint: tc.current}}, history, flaps)
			if len(facts) != 1 || facts[0].peer != "desk-one" || facts[0].fact != want {
				t.Fatalf("facts = %+v, want %+v", facts, want)
			}
		})
	}
}

func TestBuildFactsSkipsUnparsableCurrentEndpointAndClosesLabels(t *testing.T) {
	facts := buildFacts([]offender{
		{peer: "desk-one", zone: "admin", deviceType: "desktop", endpoint: "not-an-endpoint"},
		{peer: "desk-two", zone: "free text", deviceType: "198.51.100.1", endpoint: "198.51.100.2:51820"},
	}, nil, nil)
	if len(facts) != 1 || facts[0].peer != "desk-two" {
		t.Fatalf("facts = %+v, want only desk-two", facts)
	}
	if facts[0].fact.Zone != "unknown" || facts[0].fact.DeviceType != "unknown" {
		t.Fatalf("fact = %+v, want unknown zone and device type", facts[0].fact)
	}
}
