package stats

import (
	"encoding/json"
	"sort"
	"testing"
	"time"

	"openward/src/types"
)

func TestPeerJSONKeysUnchangedAndNoID(t *testing.T) {
	peer := Peer{
		ID:            42,
		Name:          "alpha",
		IP:            "10.200.200.2",
		Zone:          types.RoleAdmin,
		DeviceType:    types.Desktop,
		Endpoint:      "203.0.113.7:51820",
		LastHandshake: 1700000000,
		RX:            11,
		TX:            22,
		CreatedAt:     time.Unix(1700000000, 0).UTC(),
	}
	raw, err := json.Marshal(peer)
	if err != nil {
		t.Fatalf("marshal peer: %v", err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("unmarshal peer: %v", err)
	}
	got := make([]string, 0, len(object))
	for key := range object {
		got = append(got, key)
	}
	sort.Strings(got)
	want := []string{"CreatedAt", "DeviceType", "Endpoint", "IP", "LastHandshake", "Name", "RX", "TX", "Zone"}
	if len(got) != len(want) {
		t.Fatalf("peer JSON keys = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("peer JSON keys = %v, want %v", got, want)
		}
	}
	if _, ok := object["ID"]; ok {
		t.Fatalf("peer JSON contains ID: %s", raw)
	}
	if _, ok := object["id"]; ok {
		t.Fatalf("peer JSON contains id: %s", raw)
	}

	rawSnapshot, err := json.Marshal(Snapshot{LiveStatsOK: true, Peers: []Peer{peer}})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(rawSnapshot, &snapshot); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if len(snapshot) != 2 {
		t.Fatalf("snapshot JSON keys = %v, want LiveStatsOK and Peers", snapshot)
	}
	for _, key := range []string{"LiveStatsOK", "Peers"} {
		if _, ok := snapshot[key]; !ok {
			t.Fatalf("snapshot JSON missing %s: %s", key, rawSnapshot)
		}
	}
}
