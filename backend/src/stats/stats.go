// Package stats builds read-only snapshots of the active peers by merging the
// database rows with the live WireGuard counters. Snapshots never contain
// private keys, preshared keys or client configurations.
package stats

import (
	"time"

	"openward/src/types"
)

// PeerSource lists the active peers from the database.
type PeerSource interface {
	GetActivePeers() ([]types.Peer, error)
}

// LiveSource returns the live WireGuard peer counters.
type LiveSource interface {
	LivePeerStats() ([]types.LivePeerStats, error)
}

// Peer is one active peer as exposed to metrics and to the future MCP server.
type Peer struct {
	ID            int `json:"-"`
	Name          string
	IP            string
	Zone          types.NetworkRole
	DeviceType    types.DeviceType
	Endpoint      string
	LastHandshake int64
	RX            uint64
	TX            uint64
	CreatedAt     time.Time
}

// Snapshot is a read-only view of the active peers.
type Snapshot struct {
	// Peers are the active peers in database order, merged with live counters.
	Peers []Peer
	// LiveStatsOK reports whether the WireGuard counters were read successfully.
	LiveStatsOK bool
}

// Collector builds snapshots from the injected sources.
type Collector struct {
	Peers PeerSource
	Live  LiveSource
}

// Snapshot merges the active database peers with the live counters by public
// key. A live stats error is not fatal: the database rows are returned with
// zero counters and LiveStatsOK is false.
func (c Collector) Snapshot() (Snapshot, error) {
	peers, err := c.Peers.GetActivePeers()
	if err != nil {
		return Snapshot{}, err
	}

	snapshot := Snapshot{Peers: make([]Peer, 0, len(peers))}
	byKey := make(map[string]types.LivePeerStats)
	if c.Live != nil {
		live, liveErr := c.Live.LivePeerStats()
		if liveErr == nil {
			snapshot.LiveStatsOK = true
			for _, stat := range live {
				byKey[stat.PublicKey] = stat
			}
		}
	}

	for _, peer := range peers {
		row := Peer{
			ID:         peer.ID,
			Name:       peer.Name,
			IP:         peer.IPAddress,
			Zone:       peer.NetworkRole,
			DeviceType: peer.DeviceType,
			CreatedAt:  peer.CreatedAt,
		}
		if stat, ok := byKey[peer.PublicKey]; ok {
			row.Endpoint = stat.Endpoint
			row.LastHandshake = stat.LastHandshake
			row.RX = stat.TransferRX
			row.TX = stat.TransferTX
		}
		snapshot.Peers = append(snapshot.Peers, row)
	}

	return snapshot, nil
}
