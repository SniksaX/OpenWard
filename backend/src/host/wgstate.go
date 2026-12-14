package host

import (
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	wgSyncSuccess   atomic.Bool
	wgSyncTimestamp atomic.Int64
)

// RecordWGConfigSync records the outcome of one SyncWgConfig attempt.
func RecordWGConfigSync(success bool, at time.Time) {
	wgSyncSuccess.Store(success)
	wgSyncTimestamp.Store(at.Unix())
}

// WGConfigSyncState returns the last recorded sync outcome and Unix timestamp.
func WGConfigSyncState() (bool, int64) {
	return wgSyncSuccess.Load(), wgSyncTimestamp.Load()
}

// PeerCountFunc returns one peer count.
type PeerCountFunc func() (int, error)

// WGStateCollector reports WireGuard config sync state and peer counts from the
// database and the kernel.
type WGStateCollector struct {
	state       func() (bool, int64)
	dbCount     PeerCountFunc
	kernelCount PeerCountFunc

	syncSuccess   *prometheus.Desc
	lastSync      *prometheus.Desc
	dbActive      *prometheus.Desc
	kernelPeers   *prometheus.Desc
	scrapeSuccess *prometheus.Desc
}

// NewWGStateCollector builds the WireGuard state collector.
func NewWGStateCollector(dbCount, kernelCount PeerCountFunc) *WGStateCollector {
	return newWGStateCollector(WGConfigSyncState, dbCount, kernelCount)
}

func newWGStateCollector(state func() (bool, int64), dbCount, kernelCount PeerCountFunc) *WGStateCollector {
	return &WGStateCollector{
		state:       state,
		dbCount:     dbCount,
		kernelCount: kernelCount,
		syncSuccess: prometheus.NewDesc(
			"openward_wg_config_sync_success",
			"Whether the last wg0.conf sync attempt succeeded (1) or failed (0).",
			nil, nil,
		),
		lastSync: prometheus.NewDesc(
			"openward_wg_config_last_sync_timestamp_seconds",
			"Unix timestamp of the last wg0.conf sync attempt.",
			nil, nil,
		),
		dbActive: prometheus.NewDesc(
			"openward_wg_peers_db_active",
			"Active peers in the database.",
			nil, nil,
		),
		kernelPeers: prometheus.NewDesc(
			"openward_wg_peers_kernel",
			"Peers reported by the WireGuard kernel state.",
			nil, nil,
		),
		scrapeSuccess: prometheus.NewDesc(
			"openward_wg_config_scrape_success",
			"Whether the last WireGuard state scrape succeeded.",
			nil, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *WGStateCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.syncSuccess
	ch <- c.lastSync
	ch <- c.dbActive
	ch <- c.kernelPeers
	ch <- c.scrapeSuccess
}

// Collect implements prometheus.Collector.
func (c *WGStateCollector) Collect(ch chan<- prometheus.Metric) {
	success := 1.0
	syncOK, timestamp := c.state()
	value := 0.0
	if syncOK {
		value = 1.0
	}
	ch <- prometheus.MustNewConstMetric(c.syncSuccess, prometheus.GaugeValue, value)
	ch <- prometheus.MustNewConstMetric(c.lastSync, prometheus.GaugeValue, float64(timestamp))

	if c.dbCount == nil {
		success = 0
	} else if count, err := c.dbCount(); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.dbActive, prometheus.GaugeValue, float64(count))
	}

	if c.kernelCount == nil {
		success = 0
	} else if count, err := c.kernelCount(); err != nil {
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.kernelPeers, prometheus.GaugeValue, float64(count))
	}

	if success == 0 {
		ch <- prometheus.MustNewConstMetric(c.scrapeSuccess, prometheus.GaugeValue, 0)
		return
	}
	ch <- prometheus.MustNewConstMetric(c.scrapeSuccess, prometheus.GaugeValue, 1)
}
