package metrics

import (
	"errors"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"openward/src/stats"
	"openward/src/types"
)

type fakePeerSource struct {
	peers []types.Peer
	err   error
}

func (f fakePeerSource) GetActivePeers() ([]types.Peer, error) {
	return f.peers, f.err
}

type fakeLiveSource struct {
	stats []types.LivePeerStats
	err   error
}

func (f fakeLiveSource) LivePeerStats() ([]types.LivePeerStats, error) {
	return f.stats, f.err
}

func newTestMetrics(peers []types.Peer, live []types.LivePeerStats, liveErr error) *Metrics {
	return New(stats.Collector{
		Peers: fakePeerSource{peers: peers},
		Live:  fakeLiveSource{stats: live, err: liveErr},
	})
}

func gatherFamilies(t *testing.T, m *Metrics) map[string]*dto.MetricFamily {
	t.Helper()
	families, err := m.registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]*dto.MetricFamily, len(families))
	for _, family := range families {
		out[family.GetName()] = family
	}
	return out
}

func labelValue(metric *dto.Metric, name string) string {
	for _, label := range metric.GetLabel() {
		if label.GetName() == name {
			return label.GetValue()
		}
	}
	return ""
}

func zoneCounts(t *testing.T, m *Metrics) map[string]float64 {
	t.Helper()
	family, ok := gatherFamilies(t, m)["openward_peers_active"]
	if !ok {
		t.Fatal("openward_peers_active family missing")
	}
	counts := make(map[string]float64, len(family.GetMetric()))
	for _, metric := range family.GetMetric() {
		counts[labelValue(metric, "zone")] = metric.GetGauge().GetValue()
	}
	return counts
}

func peer(name string, ip string, key string, zone types.NetworkRole) types.Peer {
	return types.Peer{Name: name, IPAddress: ip, PublicKey: key, NetworkRole: zone}
}

func TestPeersActiveByZone(t *testing.T) {
	zero := map[string]float64{
		"admin": 0, "hidden_server": 0, "shared_server": 0,
		"employee": 0, "gamer": 0, "guest": 0,
	}
	oneEach := map[string]float64{
		"admin": 1, "hidden_server": 1, "shared_server": 1,
		"employee": 1, "gamer": 1, "guest": 1,
	}
	several := map[string]float64{
		"admin": 2, "hidden_server": 0, "shared_server": 0,
		"employee": 1, "gamer": 0, "guest": 1,
	}
	withUnknown := map[string]float64{
		"admin": 1, "hidden_server": 0, "shared_server": 0,
		"employee": 1, "gamer": 0, "guest": 0,
	}

	tests := []struct {
		name  string
		peers []types.Peer
		want  map[string]float64
	}{
		{name: "empty", peers: nil, want: zero},
		{
			name: "one per zone",
			peers: []types.Peer{
				peer("admin-1", "10.200.200.2", "pk-1", types.RoleAdmin),
				peer("hidden-1", "10.200.200.16", "pk-2", types.RoleHiddenServer),
				peer("shared-1", "10.200.200.50", "pk-3", types.RoleSharedServer),
				peer("employee-1", "10.200.200.100", "pk-4", types.RoleEmployee),
				peer("gamer-1", "10.200.200.150", "pk-5", types.RoleGamer),
				peer("guest-1", "10.200.200.200", "pk-6", types.RoleGuest),
			},
			want: oneEach,
		},
		{
			name: "several in some zones",
			peers: []types.Peer{
				peer("admin-1", "10.200.200.2", "pk-1", types.RoleAdmin),
				peer("admin-2", "10.200.200.3", "pk-2", types.RoleAdmin),
				peer("employee-1", "10.200.200.100", "pk-3", types.RoleEmployee),
				peer("guest-1", "10.200.200.200", "pk-4", types.RoleGuest),
			},
			want: several,
		},
		{
			name: "unknown role is ignored",
			peers: []types.Peer{
				peer("admin-1", "10.200.200.2", "pk-1", types.RoleAdmin),
				peer("legacy", "10.200.200.100", "pk-2", types.NetworkRole("legacy_zone")),
				peer("employee-1", "10.200.200.110", "pk-3", types.RoleEmployee),
			},
			want: withUnknown,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMetrics(tc.peers, nil, nil)
			got := zoneCounts(t, m)
			if len(got) != 6 {
				t.Fatalf("zone series = %d, want 6: %v", len(got), got)
			}
			for zone, want := range tc.want {
				if got[zone] != want {
					t.Fatalf("zone %q = %v, want %v (all: %v)", zone, got[zone], want, got)
				}
			}
		})
	}
}

func TestScrapeSuccessWhenLiveStatsOK(t *testing.T) {
	peers := []types.Peer{peer("admin-1", "10.200.200.2", "pk-1", types.RoleAdmin)}
	m := newTestMetrics(peers, []types.LivePeerStats{{PublicKey: "pk-1", TransferRX: 1, TransferTX: 2}}, nil)

	family, ok := gatherFamilies(t, m)["openward_wireguard_scrape_success"]
	if !ok {
		t.Fatal("openward_wireguard_scrape_success family missing")
	}
	if got := family.GetMetric()[0].GetGauge().GetValue(); got != 1 {
		t.Fatalf("scrape success = %v, want 1", got)
	}
}

func TestPeerSeriesOmittedWithoutHandshake(t *testing.T) {
	now := time.Unix(1700000000, 0)
	peers := []types.Peer{
		peer("alpha", "10.200.200.2", "pk-alpha", types.RoleAdmin),
		peer("beta", "10.200.200.100", "pk-beta", types.RoleEmployee),
	}
	live := []types.LivePeerStats{{PublicKey: "pk-beta", LastHandshake: now.Unix() - 30, TransferRX: 5, TransferTX: 6}}
	m := newTestMetrics(peers, live, nil)
	m.peerMetrics.now = func() time.Time { return now }

	families := gatherFamilies(t, m)

	ageFamily, ok := families["openward_peer_last_handshake_age_seconds"]
	if !ok {
		t.Fatal("handshake age family missing")
	}
	if len(ageFamily.GetMetric()) != 1 {
		t.Fatalf("handshake age series = %d, want 1", len(ageFamily.GetMetric()))
	}
	metric := ageFamily.GetMetric()[0]
	if got := labelValue(metric, "peer"); got != "beta" {
		t.Fatalf("handshake age peer = %q, want beta", got)
	}
	if got := metric.GetGauge().GetValue(); got != 30 {
		t.Fatalf("handshake age = %v, want 30", got)
	}

	for _, name := range []string{"openward_peer_receive_bytes_total", "openward_peer_transmit_bytes_total"} {
		family, ok := families[name]
		if !ok {
			t.Fatalf("%s family missing", name)
		}
		if len(family.GetMetric()) != 2 {
			t.Fatalf("%s series = %d, want 2", name, len(family.GetMetric()))
		}
	}
}

func TestLiveStatsErrorServesPeersActive(t *testing.T) {
	peers := []types.Peer{peer("alpha", "10.200.200.2", "pk-alpha", types.RoleAdmin)}
	m := newTestMetrics(peers, nil, errors.New("wgctrl unavailable"))

	families := gatherFamilies(t, m)
	successFamily, ok := families["openward_wireguard_scrape_success"]
	if !ok {
		t.Fatal("openward_wireguard_scrape_success family missing")
	}
	if got := successFamily.GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("scrape success = %v, want 0", got)
	}
	counts := zoneCounts(t, m)
	if len(counts) != 6 {
		t.Fatalf("zone series = %d, want 6", len(counts))
	}
	if counts["admin"] != 1 {
		t.Fatalf("admin zone = %v, want 1", counts["admin"])
	}
	for _, name := range []string{"openward_peer_last_handshake_age_seconds", "openward_peer_receive_bytes_total", "openward_peer_transmit_bytes_total"} {
		if _, ok := families[name]; ok {
			t.Fatalf("%s must not be served when live stats fail", name)
		}
	}
}

func TestDatabaseErrorSetsScrapeFailure(t *testing.T) {
	m := New(stats.Collector{
		Peers: fakePeerSource{err: errors.New("database unavailable")},
		Live:  fakeLiveSource{},
	})

	families := gatherFamilies(t, m)
	successFamily, ok := families["openward_wireguard_scrape_success"]
	if !ok {
		t.Fatal("openward_wireguard_scrape_success family missing")
	}
	if got := successFamily.GetMetric()[0].GetGauge().GetValue(); got != 0 {
		t.Fatalf("scrape success = %v, want 0", got)
	}
	if _, ok := families["openward_peers_active"]; ok {
		t.Fatal("openward_peers_active must not be served when the database fails")
	}
}

func TestAlwaysOnValue(t *testing.T) {
	tests := []struct {
		name       string
		zone       types.NetworkRole
		deviceType types.DeviceType
		want       float64
	}{
		{name: "hidden_server server", zone: types.RoleHiddenServer, deviceType: types.Server, want: 1},
		{name: "hidden_server desktop", zone: types.RoleHiddenServer, deviceType: types.Desktop, want: 1},
		{name: "hidden_server mobile", zone: types.RoleHiddenServer, deviceType: types.Mobile, want: 1},
		{name: "hidden_server unknown", zone: types.RoleHiddenServer, deviceType: types.DeviceType("laptop"), want: 1},
		{name: "shared_server server", zone: types.RoleSharedServer, deviceType: types.Server, want: 1},
		{name: "shared_server desktop", zone: types.RoleSharedServer, deviceType: types.Desktop, want: 1},
		{name: "shared_server mobile", zone: types.RoleSharedServer, deviceType: types.Mobile, want: 1},
		{name: "admin server", zone: types.RoleAdmin, deviceType: types.Server, want: 1},
		{name: "admin desktop", zone: types.RoleAdmin, deviceType: types.Desktop, want: 0},
		{name: "admin mobile", zone: types.RoleAdmin, deviceType: types.Mobile, want: 0},
		{name: "employee server", zone: types.RoleEmployee, deviceType: types.Server, want: 1},
		{name: "employee desktop", zone: types.RoleEmployee, deviceType: types.Desktop, want: 0},
		{name: "employee mobile", zone: types.RoleEmployee, deviceType: types.Mobile, want: 0},
		{name: "gamer server", zone: types.RoleGamer, deviceType: types.Server, want: 1},
		{name: "gamer desktop", zone: types.RoleGamer, deviceType: types.Desktop, want: 0},
		{name: "gamer mobile", zone: types.RoleGamer, deviceType: types.Mobile, want: 0},
		{name: "guest server", zone: types.RoleGuest, deviceType: types.Server, want: 1},
		{name: "guest desktop", zone: types.RoleGuest, deviceType: types.Desktop, want: 0},
		{name: "guest mobile", zone: types.RoleGuest, deviceType: types.Mobile, want: 0},
		{name: "unknown zone server", zone: types.NetworkRole("unknown"), deviceType: types.Server, want: 1},
		{name: "unknown zone desktop", zone: types.NetworkRole("unknown"), deviceType: types.Desktop, want: 0},
		{name: "unknown zone unknown device", zone: types.NetworkRole("unknown"), deviceType: types.DeviceType("laptop"), want: 0},
		{name: "laptop device in admin", zone: types.RoleAdmin, deviceType: types.DeviceType("laptop"), want: 0},
		{name: "unknown device in employee", zone: types.RoleEmployee, deviceType: types.DeviceType("unknown"), want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := alwaysOnValue(tc.zone, tc.deviceType); got != tc.want {
				t.Fatalf("alwaysOnValue(%q, %q) = %v, want %v", tc.zone, tc.deviceType, got, tc.want)
			}
		})
	}
}

func TestPeerAlwaysOn(t *testing.T) {
	peers := []types.Peer{
		{Name: "srv", IPAddress: "10.200.200.16", PublicKey: "pk-srv", NetworkRole: types.RoleHiddenServer, DeviceType: types.Server},
		{Name: "desk", IPAddress: "10.200.200.2", PublicKey: "pk-desk", NetworkRole: types.RoleAdmin, DeviceType: types.Desktop},
		{Name: "mob", IPAddress: "10.200.200.100", PublicKey: "pk-mob", NetworkRole: types.RoleEmployee, DeviceType: types.Mobile},
		{Name: "legacy", IPAddress: "10.200.200.200", PublicKey: "pk-legacy", NetworkRole: types.RoleGuest},
		{Name: "shared", IPAddress: "10.200.200.20", PublicKey: "pk-shared", NetworkRole: types.RoleSharedServer, DeviceType: types.Desktop},
		{Name: "adminsrv", IPAddress: "10.200.200.21", PublicKey: "pk-adminsrv", NetworkRole: types.RoleAdmin, DeviceType: types.Server},
		{Name: "workstation", IPAddress: "10.200.200.22", PublicKey: "pk-workstation", NetworkRole: types.RoleAdmin, DeviceType: types.DeviceType("laptop")},
	}
	m := newTestMetrics(peers, nil, errors.New("wgctrl unavailable"))

	families := gatherFamilies(t, m)
	family, ok := families["openward_peer_always_on"]
	if !ok {
		t.Fatal("openward_peer_always_on family missing")
	}
	if len(family.GetMetric()) != len(peers) {
		t.Fatalf("always_on series = %d, want %d", len(family.GetMetric()), len(peers))
	}
	want := map[string]float64{"srv": 1, "desk": 0, "mob": 0, "legacy": 0, "shared": 1, "adminsrv": 1, "workstation": 0}
	for _, metric := range family.GetMetric() {
		name := labelValue(metric, "peer")
		if got := metric.GetGauge().GetValue(); got != want[name] {
			t.Fatalf("always_on[%q] = %v, want %v", name, got, want[name])
		}
		if labelValue(metric, "zone") == "" {
			t.Fatalf("always_on[%q] has no zone label", name)
		}
		if len(metric.GetLabel()) != 2 {
			t.Fatalf("always_on[%q] labels = %v, want peer and zone only", name, metric.GetLabel())
		}
	}
}

func TestPeerEndpointInfo(t *testing.T) {
	peers := []types.Peer{
		{Name: "alpha", IPAddress: "10.200.200.2", PublicKey: "pk-alpha", NetworkRole: types.RoleAdmin, DeviceType: types.Desktop},
		{Name: "beta", IPAddress: "10.200.200.100", PublicKey: "pk-beta", NetworkRole: types.RoleEmployee, DeviceType: types.Mobile},
	}
	live := []types.LivePeerStats{
		{PublicKey: "pk-alpha", Endpoint: "203.0.113.7:51820"},
		{PublicKey: "pk-beta", Endpoint: ""},
	}
	m := newTestMetrics(peers, live, nil)

	family, ok := gatherFamilies(t, m)["openward_peer_endpoint_info"]
	if !ok {
		t.Fatal("openward_peer_endpoint_info family missing")
	}
	if len(family.GetMetric()) != 1 {
		t.Fatalf("endpoint_info series = %d, want 1", len(family.GetMetric()))
	}
	metric := family.GetMetric()[0]
	if got := metric.GetGauge().GetValue(); got != 1 {
		t.Fatalf("endpoint_info value = %v, want 1", got)
	}
	if got := labelValue(metric, "peer"); got != "alpha" {
		t.Fatalf("endpoint_info peer = %q, want alpha", got)
	}
	if got := labelValue(metric, "zone"); got != "admin" {
		t.Fatalf("endpoint_info zone = %q, want admin", got)
	}
	if got := labelValue(metric, "endpoint"); got != "203.0.113.7:51820" {
		t.Fatalf("endpoint_info endpoint = %q, want 203.0.113.7:51820", got)
	}
	if got := labelValue(metric, "device_type"); got != "desktop" {
		t.Fatalf("endpoint_info device_type = %q, want desktop", got)
	}
	if len(metric.GetLabel()) != 4 {
		t.Fatalf("endpoint_info labels = %v, want peer, zone, device_type and endpoint", metric.GetLabel())
	}

	failed := newTestMetrics(peers, nil, errors.New("wgctrl unavailable"))
	if _, ok := gatherFamilies(t, failed)["openward_peer_endpoint_info"]; ok {
		t.Fatal("endpoint_info must not be served when live stats fail")
	}
}

func TestPeerAge(t *testing.T) {
	now := time.Unix(1700000100, 0)
	peers := []types.Peer{
		{Name: "alpha", IPAddress: "10.200.200.2", PublicKey: "pk-alpha", NetworkRole: types.RoleAdmin, DeviceType: types.Desktop, CreatedAt: time.Unix(1700000000, 0)},
		{Name: "beta", IPAddress: "10.200.200.100", PublicKey: "pk-beta", NetworkRole: types.RoleEmployee, DeviceType: types.Mobile},
	}
	m := newTestMetrics(peers, nil, errors.New("wgctrl unavailable"))
	m.peerMetrics.now = func() time.Time { return now }

	family, ok := gatherFamilies(t, m)["openward_peer_age_seconds"]
	if !ok {
		t.Fatal("openward_peer_age_seconds family missing")
	}
	if len(family.GetMetric()) != 1 {
		t.Fatalf("peer age series = %d, want 1 (zero created_at omitted)", len(family.GetMetric()))
	}
	metric := family.GetMetric()[0]
	if got := labelValue(metric, "peer"); got != "alpha" {
		t.Fatalf("peer age peer = %q, want alpha", got)
	}
	if got := labelValue(metric, "zone"); got != "admin" {
		t.Fatalf("peer age zone = %q, want admin", got)
	}
	if got := metric.GetGauge().GetValue(); got != 100 {
		t.Fatalf("peer age = %v, want 100", got)
	}
	if len(metric.GetLabel()) != 2 {
		t.Fatalf("peer age labels = %v, want peer and zone only", metric.GetLabel())
	}
}
