package metrics

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/db"
	"openward/src/stats"
	"openward/src/types"
)

func endpointIPPeer(id int, name, tunnelIP string, device types.DeviceType, endpoint string) stats.Peer {
	return stats.Peer{ID: id, Name: name, IP: tunnelIP, Zone: types.RoleEmployee, DeviceType: device, Endpoint: endpoint}
}

func gatherEndpointMetric(t *testing.T, collector prometheus.Collector, familyName string) map[string]float64 {
	t.Helper()
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	out := make(map[string]float64)
	for _, family := range families {
		if family.GetName() != familyName {
			continue
		}
		for _, metric := range family.GetMetric() {
			key := ""
			for _, label := range metric.GetLabel() {
				if label.GetName() == "endpoint" {
					t.Fatalf("endpoint must never be a metric label")
				}
				if label.GetName() == "peer" {
					key = label.GetValue()
				}
			}
			out[key] = metric.GetCounter().GetValue()
		}
	}
	return out
}

func endpointLabelCheck(t *testing.T, collector prometheus.Collector, familyName string, wantDevice string) {
	t.Helper()
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	for _, family := range families {
		if family.GetName() != familyName {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := make(map[string]string)
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if len(labels) != 3 || labels["peer"] == "" || labels["zone"] == "" {
				t.Fatalf("labels = %v, want peer, zone and device_type only", labels)
			}
			if labels["device_type"] != wantDevice {
				t.Fatalf("device_type = %q, want %q", labels["device_type"], wantDevice)
			}
		}
	}
}

type staticEndpointSource struct {
	snapshot stats.Snapshot
}

func (s staticEndpointSource) Snapshot() (stats.Snapshot, error) {
	return s.snapshot, nil
}

func TestEndpointIPPortAndIPv6Semantics(t *testing.T) {
	peer := endpointIPPeer(7, "laptop", "10.200.200.50", types.Mobile, "203.0.113.10:51820")
	source := &sequenceSource{snapshots: []stats.Snapshot{
		{Peers: []stats.Peer{peer}},
		{Peers: []stats.Peer{endpointIPPeer(7, "laptop", "10.200.200.50", types.Mobile, "203.0.113.10:60000")}},
		{Peers: []stats.Peer{endpointIPPeer(7, "laptop", "10.200.200.50", types.Mobile, "203.0.113.11:60000")}},
	}}
	collector := newEndpointChangeCollector(source)
	now := time.Unix(1800000000, 0)
	collector.now = func() time.Time { return now }

	var changes map[string]float64
	var labelsCollector *endpointChangeCollector
	for i := range source.snapshots {
		if i > 0 {
			now = now.Add(time.Minute)
		}
		changes = gatherEndpointMetric(t, collector, "openward_peer_endpoint_changes_total")
		labelsCollector = collector
	}
	if changes["laptop"] != 1 {
		t.Fatalf("changes = %v, want only the IP change counted (port-only change ignored)", changes)
	}
	endpointLabelCheck(t, labelsCollector, "openward_peer_endpoint_changes_total", "mobile")

	// IPv6 brackets and port-only changes on the same address.
	source6 := &sequenceSource{snapshots: []stats.Snapshot{
		{Peers: []stats.Peer{endpointIPPeer(8, "six", "10.200.200.51", types.Server, "[2001:db8::1]:51820")}},
		{Peers: []stats.Peer{endpointIPPeer(8, "six", "10.200.200.51", types.Server, "[2001:db8::1]:51821")}},
		{Peers: []stats.Peer{endpointIPPeer(8, "six", "10.200.200.51", types.Server, "[2001:db8::2]:51821")}},
	}}
	collector6 := newEndpointChangeCollector(source6)
	now6 := time.Unix(1800000000, 0)
	collector6.now = func() time.Time { return now6 }
	var changes6 map[string]float64
	for i := range source6.snapshots {
		if i > 0 {
			now6 = now6.Add(time.Minute)
		}
		changes6 = gatherEndpointMetric(t, collector6, "openward_peer_endpoint_changes_total")
	}
	if changes6["six"] != 1 {
		t.Fatalf("IPv6 changes = %v, want 1 (same address port change ignored)", changes6)
	}
	if got := endpointIP("[2001:db8::1]:51820"); got != "2001:db8::1" {
		t.Fatalf("endpointIP IPv6 = %q", got)
	}
	if got := endpointIP("not-a-host-port"); got != "not-a-host-port" {
		t.Fatalf("endpointIP fallback = %q", got)
	}
}

func TestEndpointNewIPFlapAndRestart(t *testing.T) {
	now := time.Unix(1800000000, 0)
	clock := func() time.Time { return now }
	peer := func(ip string) stats.Snapshot {
		return stats.Snapshot{Peers: []stats.Peer{endpointIPPeer(1, "phone", "10.200.200.100", types.Mobile, ip)}}
	}
	collector := newEndpointChangeCollector(&sequenceSource{snapshots: []stats.Snapshot{
		peer("203.0.113.1:51820"),
		peer("203.0.113.2:51820"),
		peer("203.0.113.1:51820"),
	}})
	collector.now = clock

	now = time.Unix(1800000000, 0)
	newIPs := gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total")
	flaps := gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
	if newIPs["phone"] != 0 || flaps["phone"] != 0 {
		t.Fatalf("first IP: new=%v flaps=%v, want 0/0", newIPs, flaps)
	}
	now = now.Add(2 * time.Minute)
	newIPs = gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total")
	if newIPs["phone"] != 1 {
		t.Fatalf("second IP new = %v, want 1", newIPs)
	}
	now = now.Add(2 * time.Minute)
	newIPs = gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total")
	flaps = gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
	if newIPs["phone"] != 1 {
		t.Fatalf("returning IP new = %v, want 1 (already seen within window)", newIPs)
	}
	if flaps["phone"] != 1 {
		t.Fatalf("A-B-A flaps = %v, want 1", flaps)
	}
	endpointLabelCheck(t, collector, "openward_peer_endpoint_flaps_total", "mobile")
}

func TestEndpointNoFlapPatterns(t *testing.T) {
	clockNow := time.Unix(1800000000, 0)
	clock := func() time.Time { return clockNow }
	peer := func(id int, ip string) stats.Peer {
		return endpointIPPeer(id, "phone", "10.200.200.100", types.Mobile, ip)
	}
	t.Run("A-B-C is not a flap", func(t *testing.T) {
		clockNow = time.Unix(1800000000, 0)
		collector := newEndpointChangeCollector(&sequenceSource{snapshots: []stats.Snapshot{
			{Peers: []stats.Peer{peer(1, "203.0.113.1:1")}},
			{Peers: []stats.Peer{peer(1, "203.0.113.2:1")}},
			{Peers: []stats.Peer{peer(1, "203.0.113.3:1")}},
		}})
		collector.now = clock
		for i := 0; i < 3; i++ {
			_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
			clockNow = clockNow.Add(time.Minute)
		}
		if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total"); got["phone"] != 0 {
			t.Fatalf("A-B-C flaps = %v, want 0", got)
		}
	})
	t.Run("A-B-A over 11 minutes is not a flap", func(t *testing.T) {
		clockNow = time.Unix(1800000000, 0)
		collector := newEndpointChangeCollector(&sequenceSource{snapshots: []stats.Snapshot{
			{Peers: []stats.Peer{peer(1, "203.0.113.1:1")}},
			{Peers: []stats.Peer{peer(1, "203.0.113.2:1")}},
			{Peers: []stats.Peer{peer(1, "203.0.113.1:1")}},
		}})
		collector.now = clock
		_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
		clockNow = clockNow.Add(time.Minute)
		_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
		clockNow = clockNow.Add(11 * time.Minute)
		_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total")
		if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total"); got["phone"] != 0 {
			t.Fatalf("slow A-B-A flaps = %v, want 0", got)
		}
	})
}

func TestEndpointDeviceTypeLabels(t *testing.T) {
	now := time.Unix(1800000000, 0)
	for _, tc := range []struct {
		device types.DeviceType
		label  string
	}{
		{types.Server, "server"},
		{types.Mobile, "mobile"},
		{types.Desktop, "desktop"},
		{"", "unknown"},
	} {
		source := staticEndpointSource{snapshot: stats.Snapshot{Peers: []stats.Peer{
			endpointIPPeer(1, "peer", "10.200.200.2", tc.device, "203.0.113.1:51820"),
		}}}
		collector := newEndpointChangeCollector(source)
		collector.now = func() time.Time { return now }
		_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_changes_total")
		endpointLabelCheck(t, collector, "openward_peer_endpoint_changes_total", tc.label)
	}
}

func TestEndpointRestartUsesPersistedIPs(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "endpoint-metrics.db"))
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer app.SQL.Close()
	if err := app.EndpointIPs.CreateTable(); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	now := time.Unix(1800000000, 0)
	clock := func() time.Time { return now }
	snapshot := stats.Snapshot{Peers: []stats.Peer{
		endpointIPPeer(1, "alpha", "10.200.200.2", types.Desktop, "203.0.113.1:51820"),
	}}
	source := func() snapshotSource { return staticEndpointSource{snapshot: snapshot} }

	first := newEndpointChangeCollector(source(), app.EndpointIPs)
	first.now = clock
	_ = gatherEndpointMetric(t, first, "openward_peer_endpoint_new_ip_total")

	// Simulate a process restart: new collector, same database.
	restarted := newEndpointChangeCollector(source(), app.EndpointIPs)
	restarted.now = func() time.Time { return now.Add(time.Minute) }
	if got := gatherEndpointMetric(t, restarted, "openward_peer_endpoint_new_ip_total"); got["alpha"] != 0 {
		t.Fatalf("restart new IP = %v, want 0 for a persisted IP", got)
	}
	if got := gatherEndpointMetric(t, restarted, "openward_peer_endpoint_changes_total"); got["alpha"] != 0 {
		t.Fatalf("restart changes = %v, want 0 for the baseline IP", got)
	}
}

type failingEndpointStore struct{}

func (failingEndpointStore) ObserveEndpointIP(int, string, time.Time, time.Duration) (bool, error) {
	return false, errors.New("store unavailable")
}

func TestEndpointStoreFailureDoesNotBlockMetrics(t *testing.T) {
	source := staticEndpointSource{snapshot: stats.Snapshot{Peers: []stats.Peer{
		endpointIPPeer(1, "alpha", "10.200.200.2", types.Mobile, "203.0.113.1:51820"),
	}}}
	collector := newEndpointChangeCollector(source, failingEndpointStore{})
	collector.now = func() time.Time { return time.Unix(1800000000, 0) }
	if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_changes_total"); len(got) != 1 {
		t.Fatalf("metrics missing after store error: %v", got)
	}
	if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total"); got["alpha"] != 0 {
		t.Fatalf("new IP after store error = %v, want 0", got)
	}
	if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_flaps_total"); len(got) != 1 {
		t.Fatalf("flap metric missing after store error: %v", got)
	}
}

func TestEndpointOldIPIsPrunedAndCountsNewAfterLookback(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "endpoint-prune.db"))
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer app.SQL.Close()
	if err := app.EndpointIPs.CreateTable(); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	now := time.Unix(1800000000, 0)
	peer := func(ip string) stats.Snapshot {
		return stats.Snapshot{Peers: []stats.Peer{endpointIPPeer(1, "alpha", "10.200.200.2", types.Mobile, ip)}}
	}
	collector := newEndpointChangeCollector(&sequenceSource{snapshots: []stats.Snapshot{
		peer("203.0.113.1:51820"),
		peer("203.0.113.2:51820"),
	}}, app.EndpointIPs)
	collector.now = func() time.Time { return now }
	_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total")
	now = now.Add(31 * 24 * time.Hour)
	if got := gatherEndpointMetric(t, collector, "openward_peer_endpoint_new_ip_total"); got["alpha"] != 1 {
		t.Fatalf("new IP after lookback = %v, want 1", got)
	}
	var oldCount, newCount int
	if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM peer_endpoint_ips WHERE ip = '203.0.113.1'`).Scan(&oldCount); err != nil {
		t.Fatalf("count old: %v", err)
	}
	if err := app.SQL.QueryRow(`SELECT COUNT(*) FROM peer_endpoint_ips WHERE ip = '203.0.113.2'`).Scan(&newCount); err != nil {
		t.Fatalf("count new: %v", err)
	}
	if oldCount != 0 || newCount != 1 {
		t.Fatalf("pruned rows old=%d new=%d, want 0 and 1", oldCount, newCount)
	}
}

type toggledEndpointStore struct {
	err error
}

func (s *toggledEndpointStore) ObserveEndpointIP(int, string, time.Time, time.Duration) (bool, error) {
	return false, s.err
}

func TestEndpointStoreErrorRateLimited(t *testing.T) {
	var buffer bytes.Buffer
	log.SetOutput(&buffer)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	base := time.Unix(1800000000, 0)
	now := base
	source := staticEndpointSource{snapshot: stats.Snapshot{Peers: []stats.Peer{
		endpointIPPeer(1, "alpha", "10.200.200.2", types.Mobile, "203.0.113.1:51820"),
	}}}
	store := &toggledEndpointStore{err: errors.New("store unavailable")}
	collector := newEndpointChangeCollector(source, store)
	collector.now = func() time.Time { return now }
	scrape := func() {
		_ = gatherEndpointMetric(t, collector, "openward_peer_endpoint_changes_total")
	}
	errorLines := func() int { return strings.Count(buffer.String(), "endpoint IP store error") }
	recoveryLines := func() int { return strings.Count(buffer.String(), "endpoint IP store recovered") }

	scrape()
	if errorLines() != 1 {
		t.Fatalf("first error lines = %d, want 1: %q", errorLines(), buffer.String())
	}
	for i := 0; i < 3; i++ {
		now = now.Add(15 * time.Second)
		scrape()
	}
	if errorLines() != 1 {
		t.Fatalf("error lines within 5 minutes = %d, want 1: %q", errorLines(), buffer.String())
	}

	now = base.Add(5 * time.Minute)
	scrape()
	if errorLines() != 2 {
		t.Fatalf("error lines at 5 minutes = %d, want 2: %q", errorLines(), buffer.String())
	}
	if !strings.Contains(buffer.String(), "3 suppressed errors since last log") {
		t.Fatalf("5 minute log missing suppressed count: %q", buffer.String())
	}

	now = base.Add(5*time.Minute + 15*time.Second)
	scrape()
	now = base.Add(5*time.Minute + 30*time.Second)
	scrape()
	now = base.Add(10 * time.Minute)
	scrape()
	if errorLines() != 3 {
		t.Fatalf("error lines at 10 minutes = %d, want 3: %q", errorLines(), buffer.String())
	}
	if !strings.Contains(buffer.String(), "2 suppressed errors since last log") {
		t.Fatalf("second 5 minute log missing suppressed count: %q", buffer.String())
	}

	store.err = nil
	now = base.Add(10*time.Minute + 15*time.Second)
	scrape()
	if recoveryLines() != 1 {
		t.Fatalf("recovery lines = %d, want 1: %q", recoveryLines(), buffer.String())
	}
	if !strings.Contains(buffer.String(), "endpoint IP store recovered (0 suppressed errors)") {
		t.Fatalf("recovery log missing: %q", buffer.String())
	}

	// A successful scrape must not repeat the recovery line.
	now = now.Add(15 * time.Second)
	scrape()
	if recoveryLines() != 1 {
		t.Fatalf("recovery repeated: %q", buffer.String())
	}

	// A new error period logs its first error again.
	store.err = errors.New("store down again")
	now = now.Add(15 * time.Second)
	scrape()
	if errorLines() != 4 {
		t.Fatalf("new error period lines = %d, want 4: %q", errorLines(), buffer.String())
	}
}
