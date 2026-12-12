package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/stats"
)

// snapshotSource is the subset of stats.Collector used by the endpoint
// change collector.
type snapshotSource interface {
	Snapshot() (stats.Snapshot, error)
}

// endpointChangeCollector counts endpoint changes per peer tunnel IP. All
// state is in memory and resets when the process restarts.
type endpointChangeCollector struct {
	collector snapshotSource

	mu    sync.Mutex
	state map[string]*endpointState

	desc *prometheus.Desc
}

type endpointState struct {
	peer     string
	zone     string
	baseline string
	changes  float64
}

func newEndpointChangeCollector(collector snapshotSource) *endpointChangeCollector {
	return &endpointChangeCollector{
		collector: collector,
		state:     make(map[string]*endpointState),
		desc: prometheus.NewDesc(
			"openward_peer_endpoint_changes_total",
			"Endpoint changes observed per peer since the process started.",
			[]string{"peer", "zone"}, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *endpointChangeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.desc
}

// Collect implements prometheus.Collector.
func (c *endpointChangeCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot, err := c.collector.Snapshot()
	if err != nil {
		return
	}

	active := make(map[string]bool, len(snapshot.Peers))
	for _, peer := range snapshot.Peers {
		if peer.IP == "" {
			continue
		}
		active[peer.IP] = true

		state, ok := c.state[peer.IP]
		if !ok {
			state = &endpointState{}
			c.state[peer.IP] = state
		}
		state.peer = peer.Name
		state.zone = string(peer.Zone)

		if peer.Endpoint == "" {
			// Empty endpoints are ignored and never reset the baseline.
			continue
		}
		if state.baseline == "" {
			state.baseline = peer.Endpoint
			continue
		}
		if state.baseline != peer.Endpoint {
			state.baseline = peer.Endpoint
			state.changes++
		}
	}

	for key := range c.state {
		if !active[key] {
			delete(c.state, key)
		}
	}

	for _, state := range c.state {
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.CounterValue, state.changes, state.peer, state.zone)
	}
}
