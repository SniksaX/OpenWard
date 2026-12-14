package host

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRecordWGConfigSync(t *testing.T) {
	RecordWGConfigSync(false, time.Unix(0, 0))
	ok, timestamp := WGConfigSyncState()
	if ok || timestamp != 0 {
		t.Fatalf("initial state = (%v, %d), want (false, 0)", ok, timestamp)
	}

	RecordWGConfigSync(true, time.Unix(1700000000, 0))
	ok, timestamp = WGConfigSyncState()
	if !ok || timestamp != 1700000000 {
		t.Fatalf("success state = (%v, %d), want (true, 1700000000)", ok, timestamp)
	}

	RecordWGConfigSync(false, time.Unix(1700000100, 0))
	ok, timestamp = WGConfigSyncState()
	if ok || timestamp != 1700000100 {
		t.Fatalf("failure state = (%v, %d), want (false, 1700000100)", ok, timestamp)
	}
}

func TestWGStateCollector(t *testing.T) {
	state := func() (bool, int64) { return true, 1700000000 }
	counts := func(value int, err error) PeerCountFunc {
		return func() (int, error) { return value, err }
	}

	tests := []struct {
		name        string
		dbCount     PeerCountFunc
		kernelCount PeerCountFunc
		expected    string
	}{
		{
			name:        "success",
			dbCount:     counts(3, nil),
			kernelCount: counts(2, nil),
			expected: `# HELP openward_wg_config_last_sync_timestamp_seconds Unix timestamp of the last wg0.conf sync attempt.
# TYPE openward_wg_config_last_sync_timestamp_seconds gauge
openward_wg_config_last_sync_timestamp_seconds 1.7e+09
# HELP openward_wg_config_scrape_success Whether the last WireGuard state scrape succeeded.
# TYPE openward_wg_config_scrape_success gauge
openward_wg_config_scrape_success 1
# HELP openward_wg_config_sync_success Whether the last wg0.conf sync attempt succeeded (1) or failed (0).
# TYPE openward_wg_config_sync_success gauge
openward_wg_config_sync_success 1
# HELP openward_wg_peers_db_active Active peers in the database.
# TYPE openward_wg_peers_db_active gauge
openward_wg_peers_db_active 3
# HELP openward_wg_peers_kernel Peers reported by the WireGuard kernel state.
# TYPE openward_wg_peers_kernel gauge
openward_wg_peers_kernel 2
`,
		},
		{
			name:        "database error",
			dbCount:     counts(0, errors.New("database unavailable")),
			kernelCount: counts(2, nil),
			expected: `# HELP openward_wg_config_last_sync_timestamp_seconds Unix timestamp of the last wg0.conf sync attempt.
# TYPE openward_wg_config_last_sync_timestamp_seconds gauge
openward_wg_config_last_sync_timestamp_seconds 1.7e+09
# HELP openward_wg_config_scrape_success Whether the last WireGuard state scrape succeeded.
# TYPE openward_wg_config_scrape_success gauge
openward_wg_config_scrape_success 0
# HELP openward_wg_config_sync_success Whether the last wg0.conf sync attempt succeeded (1) or failed (0).
# TYPE openward_wg_config_sync_success gauge
openward_wg_config_sync_success 1
# HELP openward_wg_peers_kernel Peers reported by the WireGuard kernel state.
# TYPE openward_wg_peers_kernel gauge
openward_wg_peers_kernel 2
`,
		},
		{
			name:        "kernel error",
			dbCount:     counts(3, nil),
			kernelCount: counts(0, errors.New("wgctrl unavailable")),
			expected: `# HELP openward_wg_config_last_sync_timestamp_seconds Unix timestamp of the last wg0.conf sync attempt.
# TYPE openward_wg_config_last_sync_timestamp_seconds gauge
openward_wg_config_last_sync_timestamp_seconds 1.7e+09
# HELP openward_wg_config_scrape_success Whether the last WireGuard state scrape succeeded.
# TYPE openward_wg_config_scrape_success gauge
openward_wg_config_scrape_success 0
# HELP openward_wg_config_sync_success Whether the last wg0.conf sync attempt succeeded (1) or failed (0).
# TYPE openward_wg_config_sync_success gauge
openward_wg_config_sync_success 1
# HELP openward_wg_peers_db_active Active peers in the database.
# TYPE openward_wg_peers_db_active gauge
openward_wg_peers_db_active 3
`,
		},
		{
			name:        "missing sources",
			dbCount:     nil,
			kernelCount: nil,
			expected: `# HELP openward_wg_config_last_sync_timestamp_seconds Unix timestamp of the last wg0.conf sync attempt.
# TYPE openward_wg_config_last_sync_timestamp_seconds gauge
openward_wg_config_last_sync_timestamp_seconds 1.7e+09
# HELP openward_wg_config_scrape_success Whether the last WireGuard state scrape succeeded.
# TYPE openward_wg_config_scrape_success gauge
openward_wg_config_scrape_success 0
# HELP openward_wg_config_sync_success Whether the last wg0.conf sync attempt succeeded (1) or failed (0).
# TYPE openward_wg_config_sync_success gauge
openward_wg_config_sync_success 1
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			collector := newWGStateCollector(state, tc.dbCount, tc.kernelCount)
			if err := testutil.CollectAndCompare(collector, strings.NewReader(tc.expected)); err != nil {
				t.Fatalf("unexpected metrics:\n%v", err)
			}
		})
	}
}

func TestWGStateCollectorUsesRecordedState(t *testing.T) {
	RecordWGConfigSync(false, time.Unix(1700000200, 0))
	defer RecordWGConfigSync(false, time.Unix(0, 0))

	collector := NewWGStateCollector(
		func() (int, error) { return 1, nil },
		func() (int, error) { return 1, nil },
	)
	expected := `# HELP openward_wg_config_last_sync_timestamp_seconds Unix timestamp of the last wg0.conf sync attempt.
# TYPE openward_wg_config_last_sync_timestamp_seconds gauge
openward_wg_config_last_sync_timestamp_seconds 1.7000002e+09
# HELP openward_wg_config_scrape_success Whether the last WireGuard state scrape succeeded.
# TYPE openward_wg_config_scrape_success gauge
openward_wg_config_scrape_success 1
# HELP openward_wg_config_sync_success Whether the last wg0.conf sync attempt succeeded (1) or failed (0).
# TYPE openward_wg_config_sync_success gauge
openward_wg_config_sync_success 0
# HELP openward_wg_peers_db_active Active peers in the database.
# TYPE openward_wg_peers_db_active gauge
openward_wg_peers_db_active 1
# HELP openward_wg_peers_kernel Peers reported by the WireGuard kernel state.
# TYPE openward_wg_peers_kernel gauge
openward_wg_peers_kernel 1
`
	if err := testutil.CollectAndCompare(collector, strings.NewReader(expected)); err != nil {
		t.Fatalf("unexpected metrics:\n%v", err)
	}
}
