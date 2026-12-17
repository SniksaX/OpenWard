package mcpserver

import (
	"encoding/json"
	"sort"
	"testing"

	"openward/src/stats"
	"openward/src/types"
)

func TestListPeersPayloadKeysUnchangedAndNoID(t *testing.T) {
	deps := healthyDeps()
	deps.Stats = fakeStats{snapshot: stats.Snapshot{
		LiveStatsOK: true,
		Peers: []stats.Peer{{
			ID:            9,
			Name:          "alpha",
			IP:            "10.200.200.2",
			Zone:          types.RoleAdmin,
			DeviceType:    types.Desktop,
			Endpoint:      "203.0.113.7:51820",
			LastHandshake: 1700000000,
			RX:            1024,
			TX:            2048,
		}},
	}}
	result, err := listPeers(deps)
	if err != nil {
		t.Fatalf("listPeers: %v", err)
	}
	text := firstText(t, result)
	var payload map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("unmarshal list_peers payload: %v", err)
	}
	top := make([]string, 0, len(payload))
	for key := range payload {
		top = append(top, key)
	}
	sort.Strings(top)
	if len(top) != 2 || top[0] != "live_stats_ok" || top[1] != "peers" {
		t.Fatalf("list_peers payload keys = %v, want live_stats_ok and peers", top)
	}
	var peers []map[string]json.RawMessage
	if err := json.Unmarshal(payload["peers"], &peers); err != nil {
		t.Fatalf("unmarshal peers: %v", err)
	}
	if len(peers) != 1 {
		t.Fatalf("peers count = %d, want 1", len(peers))
	}
	keys := make([]string, 0, len(peers[0]))
	for key := range peers[0] {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	want := []string{"handshake_age_seconds", "ip", "name", "rx_bytes", "tx_bytes", "zone"}
	if len(keys) != len(want) {
		t.Fatalf("peer payload keys = %v, want %v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("peer payload keys = %v, want %v", keys, want)
		}
	}
	for _, forbidden := range []string{"id", "ID", "peer_id"} {
		if _, ok := peers[0][forbidden]; ok {
			t.Fatalf("peer payload contains %q: %s", forbidden, text)
		}
	}
}
