// Package metrics exposes Prometheus metrics for OpenWard on a private registry.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"openward/src/stats"
	"openward/src/types"
)

// allZones is every valid access zone, in badge order.
var allZones = []types.NetworkRole{
	types.RoleAdmin,
	types.RoleHiddenServer,
	types.RoleSharedServer,
	types.RoleEmployee,
	types.RoleGamer,
	types.RoleGuest,
}

// Metrics owns the private registry, the peer collector and the HTTP histogram.
type Metrics struct {
	registry     *prometheus.Registry
	httpDuration *prometheus.HistogramVec
	peerMetrics  *peerCollector
}

// New creates a private registry and registers the peer and HTTP metrics.
// An optional EndpointIPStore persists seen endpoint IPs; without one the
// collector uses an in-memory table.
func New(collector stats.Collector, endpointStores ...EndpointIPStore) *Metrics {
	registry := prometheus.NewRegistry()
	peerMetrics := newPeerCollector(collector)
	httpDuration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "openward_http_request_duration_seconds",
		Help:    "Duration of instrumented HTTP requests in seconds.",
		Buckets: prometheus.DefBuckets,
	}, []string{"route", "method", "code"})
	endpointChanges := newEndpointChangeCollector(collector, endpointStores...)
	denials := newDenialCollector()
	registry.MustRegister(peerMetrics, httpDuration, endpointChanges, denials)
	return &Metrics{registry: registry, httpDuration: httpDuration, peerMetrics: peerMetrics}
}

// Register adds extra collectors to the private registry.
func (m *Metrics) Register(collectors ...prometheus.Collector) {
	m.registry.MustRegister(collectors...)
}

// Handler serves the private registry in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Wrap instruments one route. route must be the ServeMux pattern, never the
// raw request path, so path parameters cannot leak into labels.
func (m *Metrics) Wrap(route string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next(recorder, r)
		m.httpDuration.WithLabelValues(route, r.Method, strconv.Itoa(recorder.status)).Observe(time.Since(start).Seconds())
	}
}

// statusRecorder remembers the response status without altering the response.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// peerCollector renders the peer snapshot at scrape time.
type peerCollector struct {
	collector stats.Collector
	now       func() time.Time

	peersActive   *prometheus.Desc
	alwaysOn      *prometheus.Desc
	age           *prometheus.Desc
	endpointInfo  *prometheus.Desc
	handshakeAge  *prometheus.Desc
	receiveBytes  *prometheus.Desc
	transmitBytes *prometheus.Desc
	scrapeSuccess *prometheus.Desc
}

func newPeerCollector(collector stats.Collector) *peerCollector {
	return &peerCollector{
		collector: collector,
		now:       time.Now,
		peersActive: prometheus.NewDesc(
			"openward_peers_active",
			"Number of active peers per access zone.",
			[]string{"zone"}, nil,
		),
		handshakeAge: prometheus.NewDesc(
			"openward_peer_last_handshake_age_seconds",
			"Seconds since the last WireGuard handshake for a peer.",
			[]string{"peer", "ip", "zone"}, nil,
		),
		receiveBytes: prometheus.NewDesc(
			"openward_peer_receive_bytes_total",
			"Bytes received from a peer since the interface started.",
			[]string{"peer", "ip", "zone"}, nil,
		),
		transmitBytes: prometheus.NewDesc(
			"openward_peer_transmit_bytes_total",
			"Bytes transmitted to a peer since the interface started.",
			[]string{"peer", "ip", "zone"}, nil,
		),
		scrapeSuccess: prometheus.NewDesc(
			"openward_wireguard_scrape_success",
			"Whether the live WireGuard stats were read successfully.",
			nil, nil,
		),
		alwaysOn: prometheus.NewDesc(
			"openward_peer_always_on",
			"Whether a peer's device type is expected to stay online (1) or may sleep (0).",
			[]string{"peer", "zone"}, nil,
		),
		age: prometheus.NewDesc(
			"openward_peer_age_seconds",
			"Seconds since the peer was created.",
			[]string{"peer", "zone"}, nil,
		),
		endpointInfo: prometheus.NewDesc(
			"openward_peer_endpoint_info",
			"Current WireGuard endpoint for an active peer; the value is 1 and the endpoint is the label.",
			[]string{"peer", "zone", "device_type", "endpoint"}, nil,
		),
	}
}

// Describe implements prometheus.Collector.
func (c *peerCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.peersActive
	ch <- c.alwaysOn
	ch <- c.age
	ch <- c.endpointInfo
	ch <- c.handshakeAge
	ch <- c.receiveBytes
	ch <- c.transmitBytes
	ch <- c.scrapeSuccess
}

// Collect implements prometheus.Collector.
func (c *peerCollector) Collect(ch chan<- prometheus.Metric) {
	snapshot, err := c.collector.Snapshot()
	if err != nil {
		ch <- prometheus.MustNewConstMetric(c.scrapeSuccess, prometheus.GaugeValue, 0)
		return
	}

	success := 0.0
	if snapshot.LiveStatsOK {
		success = 1
	}
	ch <- prometheus.MustNewConstMetric(c.scrapeSuccess, prometheus.GaugeValue, success)

	counts := make(map[types.NetworkRole]float64, len(allZones))
	for _, zone := range allZones {
		counts[zone] = 0
	}
	for _, peer := range snapshot.Peers {
		if _, ok := counts[peer.Zone]; ok {
			counts[peer.Zone] += 1
		}
	}
	for _, zone := range allZones {
		ch <- prometheus.MustNewConstMetric(c.peersActive, prometheus.GaugeValue, counts[zone], string(zone))
	}
	now := c.now().Unix()
	for _, peer := range snapshot.Peers {
		ch <- prometheus.MustNewConstMetric(c.alwaysOn, prometheus.GaugeValue, alwaysOnValue(peer.Zone, peer.DeviceType), peer.Name, string(peer.Zone))
		if !peer.CreatedAt.IsZero() {
			age := now - peer.CreatedAt.Unix()
			if age < 0 {
				age = 0
			}
			ch <- prometheus.MustNewConstMetric(c.age, prometheus.GaugeValue, float64(age), peer.Name, string(peer.Zone))
		}
	}

	if !snapshot.LiveStatsOK {
		return
	}

	for _, peer := range snapshot.Peers {
		labels := []string{peer.Name, peer.IP, string(peer.Zone)}
		if peer.LastHandshake != 0 {
			age := now - peer.LastHandshake
			if age < 0 {
				age = 0
			}
			ch <- prometheus.MustNewConstMetric(c.handshakeAge, prometheus.GaugeValue, float64(age), labels...)
		}
		ch <- prometheus.MustNewConstMetric(c.receiveBytes, prometheus.CounterValue, float64(peer.RX), labels...)
		ch <- prometheus.MustNewConstMetric(c.transmitBytes, prometheus.CounterValue, float64(peer.TX), labels...)
		if peer.Endpoint != "" {
			ch <- prometheus.MustNewConstMetric(c.endpointInfo, prometheus.GaugeValue, 1, peer.Name, string(peer.Zone), endpointDeviceType(peer.DeviceType), peer.Endpoint)
		}
	}
}

// alwaysOnValue reports whether a peer is expected to stay online. Only server
// zones (hidden_server, shared_server) and server devices are always on;
// desktop, mobile, laptop, admin workstations and unknown values are not.
func alwaysOnValue(zone types.NetworkRole, deviceType types.DeviceType) float64 {
	switch zone {
	case types.RoleHiddenServer, types.RoleSharedServer:
		return 1
	}
	if deviceType == types.Server {
		return 1
	}
	return 0
}
