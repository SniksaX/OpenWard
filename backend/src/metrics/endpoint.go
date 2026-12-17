package metrics

import (
	"log"
	"net"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"openward/src/stats"
	"openward/src/types"
)

const (
	// Placeholder lookback for a new endpoint IP, and the window in which an
	// A-B-A endpoint sequence is a flap.
	endpointIPLookback = 30 * 24 * time.Hour
	endpointFlapWindow = 10 * time.Minute
	// endpointStoreErrorLogInterval limits endpoint IP store error logs. The
	// first error is logged, then one line per interval with a suppressed count,
	// and one line when the store recovers.
	endpointStoreErrorLogInterval = 5 * time.Minute
)

// EndpointIPStore records endpoint IPs across process restarts.
type EndpointIPStore interface {
	ObserveEndpointIP(peerID int, ip string, now time.Time, lookback time.Duration) (bool, error)
}

// snapshotSource is the subset of stats.Collector used by the endpoint
// collector.
type snapshotSource interface {
	Snapshot() (stats.Snapshot, error)
}

// endpointChangeCollector counts IP endpoint changes, new IPs and flaps per
// peer. Changes and flaps are in memory; seen IPs may be persisted by the
// injected store so restarts do not count known IPs as new.
type endpointChangeCollector struct {
	collector snapshotSource
	store     EndpointIPStore
	now       func() time.Time

	mu    sync.Mutex
	state map[string]*endpointState
	// memory is the fallback seen-IP table when no persistent store is wired.
	memory map[int]map[string]time.Time

	storeErrActive     bool
	storeErrLastLog    time.Time
	storeErrSuppressed int

	descChanges *prometheus.Desc
	descNewIP   *prometheus.Desc
	descFlaps   *prometheus.Desc
}

type endpointState struct {
	peer       string
	zone       string
	deviceType string
	currentIP  string
	previousIP string
	lastChange time.Time
	changes    float64
	newIPs     float64
	flaps      float64
}

func newEndpointChangeCollector(collector snapshotSource, stores ...EndpointIPStore) *endpointChangeCollector {
	c := &endpointChangeCollector{
		collector: collector,
		now:       time.Now,
		state:     make(map[string]*endpointState),
		memory:    make(map[int]map[string]time.Time),
		descChanges: prometheus.NewDesc(
			"openward_peer_endpoint_changes_total",
			"IP endpoint changes observed per peer since the process started.",
			[]string{"peer", "zone", "device_type"}, nil,
		),
		descNewIP: prometheus.NewDesc(
			"openward_peer_endpoint_new_ip_total",
			"New endpoint IPs observed per peer within the lookback window.",
			[]string{"peer", "zone", "device_type"}, nil,
		),
		descFlaps: prometheus.NewDesc(
			"openward_peer_endpoint_flaps_total",
			"Endpoint IP A-B-A flaps observed per peer.",
			[]string{"peer", "zone", "device_type"}, nil,
		),
	}
	if len(stores) > 0 {
		c.store = stores[0]
	}
	return c
}

// Describe implements prometheus.Collector.
func (c *endpointChangeCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.descChanges
	ch <- c.descNewIP
	ch <- c.descFlaps
}

// endpointIP returns the IP part of an endpoint. A port-only change therefore
// does not count as an endpoint change. Unparsable values fall back to the raw
// string.
func endpointIP(endpoint string) string {
	if host, _, err := net.SplitHostPort(endpoint); err == nil {
		return host
	}
	return endpoint
}

func endpointDeviceType(deviceType types.DeviceType) string {
	if deviceType == "" {
		return "unknown"
	}
	return string(deviceType)
}

// observeIP reports whether ip is new for peerID within the lookback window.
func (c *endpointChangeCollector) observeIP(peerID int, ip string, now time.Time) (bool, error) {
	if c.store != nil {
		return c.store.ObserveEndpointIP(peerID, ip, now, endpointIPLookback)
	}
	seen := c.memory[peerID]
	if seen == nil {
		seen = make(map[string]time.Time)
		c.memory[peerID] = seen
	}
	hadAny := len(seen) > 0
	cutoff := now.Add(-endpointIPLookback).Unix()
	for candidate, lastSeen := range seen {
		if lastSeen.Unix() < cutoff {
			delete(seen, candidate)
		}
	}
	if _, ok := seen[ip]; ok {
		seen[ip] = now
		return false, nil
	}
	seen[ip] = now
	return hadAny, nil
}

// noteStoreError logs the first store error, then at most one line per
// endpointStoreErrorLogInterval with the number of suppressed errors.
func (c *endpointChangeCollector) noteStoreError(now time.Time, peerName string, err error) {
	if !c.storeErrActive {
		c.storeErrActive = true
		c.storeErrLastLog = now
		c.storeErrSuppressed = 0
		log.Printf("endpoint IP store error for peer %q: %v", peerName, err)
		return
	}
	if now.Sub(c.storeErrLastLog) >= endpointStoreErrorLogInterval {
		log.Printf("endpoint IP store error for peer %q: %v (%d suppressed errors since last log)", peerName, err, c.storeErrSuppressed)
		c.storeErrLastLog = now
		c.storeErrSuppressed = 0
		return
	}
	c.storeErrSuppressed++
}

// noteStoreRecovered logs one line when a scrape with store attempts succeeds
// after an error period.
func (c *endpointChangeCollector) noteStoreRecovered() {
	if !c.storeErrActive {
		return
	}
	log.Printf("endpoint IP store recovered (%d suppressed errors)", c.storeErrSuppressed)
	c.storeErrActive = false
	c.storeErrLastLog = time.Time{}
	c.storeErrSuppressed = 0
}

// Collect implements prometheus.Collector.
func (c *endpointChangeCollector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()

	snapshot, err := c.collector.Snapshot()
	if err != nil {
		return
	}
	now := c.now()
	storeAttempted := false
	storeFailed := false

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
		state.deviceType = endpointDeviceType(peer.DeviceType)

		if peer.Endpoint == "" {
			// Empty endpoints are ignored and never reset the baseline.
			continue
		}
		ip := endpointIP(peer.Endpoint)
		if ip == "" {
			continue
		}

		storeAttempted = true
		isNew, err := c.observeIP(peer.ID, ip, now)
		if err != nil {
			storeFailed = true
			c.noteStoreError(now, peer.Name, err)
		} else if isNew {
			state.newIPs++
		}

		if state.currentIP == "" {
			state.currentIP = ip
			continue
		}
		if state.currentIP != ip {
			state.changes++
			if state.previousIP == ip && !state.lastChange.IsZero() && now.Sub(state.lastChange) <= endpointFlapWindow {
				state.flaps++
			}
			state.previousIP = state.currentIP
			state.lastChange = now
			state.currentIP = ip
		}
	}

	if storeAttempted && !storeFailed {
		c.noteStoreRecovered()
	}

	for key := range c.state {
		if !active[key] {
			delete(c.state, key)
		}
	}

	for _, state := range c.state {
		ch <- prometheus.MustNewConstMetric(c.descChanges, prometheus.CounterValue, state.changes, state.peer, state.zone, state.deviceType)
		ch <- prometheus.MustNewConstMetric(c.descNewIP, prometheus.CounterValue, state.newIPs, state.peer, state.zone, state.deviceType)
		ch <- prometheus.MustNewConstMetric(c.descFlaps, prometheus.CounterValue, state.flaps, state.peer, state.zone, state.deviceType)
	}
}
