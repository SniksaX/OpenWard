package stats

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"openward/src/types"
)

type fakePeers struct {
	peers []types.Peer
	err   error
}

func (f fakePeers) GetActivePeers() ([]types.Peer, error) {
	return f.peers, f.err
}

type fakeLive struct {
	stats []types.LivePeerStats
	err   error
}

func (f fakeLive) LivePeerStats() ([]types.LivePeerStats, error) {
	return f.stats, f.err
}

func TestCollectorSnapshot(t *testing.T) {
	createdAt := time.Unix(1700000000, 0)
	peers := []types.Peer{
		{Name: "alpha", IPAddress: "10.200.200.2", PublicKey: "pk-alpha", DeviceType: types.Desktop, NetworkRole: types.RoleAdmin, CreatedAt: createdAt},
		{Name: "beta", IPAddress: "10.200.200.100", PublicKey: "pk-beta", DeviceType: types.Mobile, NetworkRole: types.RoleEmployee, CreatedAt: createdAt},
	}
	live := []types.LivePeerStats{
		{PublicKey: "pk-alpha", Endpoint: "203.0.113.7:51820", LastHandshake: 1700000000, TransferRX: 11, TransferTX: 22},
	}

	tests := []struct {
		name       string
		peers      []types.Peer
		peerErr    error
		live       []types.LivePeerStats
		liveErr    error
		wantPeers  []Peer
		wantLiveOK bool
		wantErr    bool
	}{
		{
			name:  "merges live counters by public key",
			peers: peers,
			live:  live,
			wantPeers: []Peer{
				{Name: "alpha", IP: "10.200.200.2", Zone: types.RoleAdmin, DeviceType: types.Desktop, Endpoint: "203.0.113.7:51820", LastHandshake: 1700000000, RX: 11, TX: 22, CreatedAt: createdAt},
				{Name: "beta", IP: "10.200.200.100", Zone: types.RoleEmployee, DeviceType: types.Mobile, CreatedAt: createdAt},
			},
			wantLiveOK: true,
		},
		{
			name:       "live stats error keeps database rows",
			peers:      peers,
			liveErr:    errors.New("wgctrl unavailable"),
			wantPeers:  []Peer{{Name: "alpha", IP: "10.200.200.2", Zone: types.RoleAdmin, DeviceType: types.Desktop, CreatedAt: createdAt}, {Name: "beta", IP: "10.200.200.100", Zone: types.RoleEmployee, DeviceType: types.Mobile, CreatedAt: createdAt}},
			wantLiveOK: false,
		},
		{
			name:    "database error is returned",
			peerErr: errors.New("database unavailable"),
			wantErr: true,
		},
		{
			name:       "empty peer list",
			wantPeers:  []Peer{},
			wantLiveOK: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			collector := Collector{
				Peers: fakePeers{peers: tc.peers, err: tc.peerErr},
				Live:  fakeLive{stats: tc.live, err: tc.liveErr},
			}
			snapshot, err := collector.Snapshot()
			if tc.wantErr {
				if err == nil {
					t.Fatal("Snapshot() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("Snapshot() error = %v", err)
			}
			if snapshot.LiveStatsOK != tc.wantLiveOK {
				t.Fatalf("LiveStatsOK = %v, want %v", snapshot.LiveStatsOK, tc.wantLiveOK)
			}
			if !reflect.DeepEqual(snapshot.Peers, tc.wantPeers) {
				t.Fatalf("Peers = %#v, want %#v", snapshot.Peers, tc.wantPeers)
			}
		})
	}
}

func TestPeerSnapshotHasNoSensitiveFields(t *testing.T) {
	peerType := reflect.TypeOf(Peer{})
	wantFields := []string{"ID", "Name", "IP", "Zone", "DeviceType", "Endpoint", "LastHandshake", "RX", "TX", "CreatedAt"}
	if peerType.NumField() != len(wantFields) {
		t.Fatalf("Peer has %d fields, want %d", peerType.NumField(), len(wantFields))
	}
	for i, name := range wantFields {
		if peerType.Field(i).Name != name {
			t.Fatalf("Peer field %d = %q, want %q", i, peerType.Field(i).Name, name)
		}
	}
}
