package metrics

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/stats"
	"openward/src/types"
)

// sequenceSource returns snapshots in order, repeating the last one.
type sequenceSource struct {
	mu        sync.Mutex
	snapshots []stats.Snapshot
	index     int
}

func (s *sequenceSource) Snapshot() (stats.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.snapshots) == 0 {
		return stats.Snapshot{}, nil
	}
	index := s.index
	if index >= len(s.snapshots) {
		index = len(s.snapshots) - 1
	}
	s.index++
	return s.snapshots[index], nil
}

func endpointPeer(name, ip string, endpoint string) stats.Peer {
	return stats.Peer{Name: name, IP: ip, Zone: types.RoleAdmin, Endpoint: endpoint}
}

func gatherEndpointChanges(t *testing.T, collector prometheus.Collector) (map[string]float64, int) {
	t.Helper()
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	changes := make(map[string]float64)
	series := 0
	for _, family := range families {
		if family.GetName() != "openward_peer_endpoint_changes_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			series++
			peerName := ""
			for _, label := range metric.GetLabel() {
				if label.GetName() == "peer" {
					peerName = label.GetValue()
				}
				if label.GetName() == "endpoint" {
					t.Fatalf("endpoint must never be a metric label")
				}
			}
			changes[peerName] = metric.GetCounter().GetValue()
		}
	}
	return changes, series
}

func TestEndpointChangeCollector(t *testing.T) {
	tests := []struct {
		name      string
		snapshots []stats.Snapshot
		want      map[string]float64
		wantCount int
	}{
		{
			name: "first sighting sets the baseline",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
			},
			want:      map[string]float64{"alpha": 0},
			wantCount: 1,
		},
		{
			name: "same endpoint does not increment",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
			},
			want:      map[string]float64{"alpha": 0},
			wantCount: 1,
		},
		{
			name: "changed endpoint increments once",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.2:51820")}},
			},
			want:      map[string]float64{"alpha": 1},
			wantCount: 1,
		},
		{
			name: "empty endpoint does not reset the baseline",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
			},
			want:      map[string]float64{"alpha": 0},
			wantCount: 1,
		},
		{
			name: "empty endpoint keeps the old baseline for a later change",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "")}},
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.2:51820")}},
			},
			want:      map[string]float64{"alpha": 1},
			wantCount: 1,
		},
		{
			name: "peer pruned after it stops being active",
			snapshots: []stats.Snapshot{
				{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
				{Peers: []stats.Peer{}},
			},
			want:      map[string]float64{},
			wantCount: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := &sequenceSource{snapshots: tc.snapshots}
			collector := newEndpointChangeCollector(source)

			var changes map[string]float64
			var series int
			for range tc.snapshots {
				changes, series = gatherEndpointChanges(t, collector)
			}
			if series != tc.wantCount {
				t.Fatalf("series = %d, want %d (%v)", series, tc.wantCount, changes)
			}
			for peer, want := range tc.want {
				if got := changes[peer]; got != want {
					t.Fatalf("changes[%q] = %v, want %v", peer, got, want)
				}
			}
		})
	}
}

func TestEndpointChangeCollectorConcurrentScrapes(t *testing.T) {
	source := &sequenceSource{snapshots: []stats.Snapshot{
		{Peers: []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")}},
	}}
	collector := newEndpointChangeCollector(source)
	registry := prometheus.NewRegistry()
	if err := registry.Register(collector); err != nil {
		t.Fatalf("register: %v", err)
	}

	var waitGroup sync.WaitGroup
	for i := 0; i < 8; i++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			for j := 0; j < 10; j++ {
				if _, err := registry.Gather(); err != nil {
					t.Errorf("gather: %v", err)
					return
				}
			}
		}()
	}
	waitGroup.Wait()
}

type lockProbeSource struct {
	mu        *sync.Mutex
	unlocked  int32
	snapshots []stats.Snapshot
	next      int32
}

func (s *lockProbeSource) Snapshot() (stats.Snapshot, error) {
	if s.mu.TryLock() {
		s.mu.Unlock()
		atomic.AddInt32(&s.unlocked, 1)
	}
	index := int(atomic.AddInt32(&s.next, 1)) - 1
	if index >= len(s.snapshots) {
		index = len(s.snapshots) - 1
	}
	return s.snapshots[index], nil
}

func TestEndpointCollectorReadsSnapshotUnderLock(t *testing.T) {
	tests := []struct {
		name    string
		peers   []stats.Peer
		scrapes int
	}{
		{
			name:    "single scrape",
			peers:   []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")},
			scrapes: 1,
		},
		{
			name:    "concurrent scrapes",
			peers:   []stats.Peer{endpointPeer("alpha", "10.200.200.2", "203.0.113.1:51820")},
			scrapes: 16,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			source := &lockProbeSource{snapshots: []stats.Snapshot{{Peers: tc.peers}}}
			collector := newEndpointChangeCollector(source)
			source.mu = &collector.mu

			var waitGroup sync.WaitGroup
			for i := 0; i < tc.scrapes; i++ {
				waitGroup.Add(1)
				go func() {
					defer waitGroup.Done()
					ch := make(chan prometheus.Metric, 256)
					collector.Collect(ch)
				}()
			}
			waitGroup.Wait()

			if got := atomic.LoadInt32(&source.unlocked); got != 0 {
				t.Fatalf("snapshot was read without holding the collector mutex %d times", got)
			}
		})
	}
}
