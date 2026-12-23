package controllers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"openward/src/db"
	"openward/src/services"
	"openward/src/types"
	"openward/src/utils"

	"golang.zx2c4.com/wireguard/wgctrl"
)

type PeersController struct {
	Service *services.PeerService
	// LiveStats is injected so peer lists can merge kernel handshake/transfer
	// counters read-only. When it is nil or errors, the database values are used.
	LiveStats func() ([]types.LivePeerStats, error)
}

// mergeLiveStats overlays live kernel counters onto database peers without
// writing anything back. Peers missing from the live stats keep their DB values.
func (c *PeersController) mergeLiveStats(peers []types.Peer) []types.Peer {
	if c.LiveStats == nil {
		return peers
	}
	stats, err := c.LiveStats()
	if err != nil {
		return peers
	}
	byKey := make(map[string]types.LivePeerStats, len(stats))
	for _, stat := range stats {
		byKey[stat.PublicKey] = stat
	}
	for i := range peers {
		stat, ok := byKey[peers[i].PublicKey]
		if !ok {
			continue
		}
		peers[i].LastHandshake = stat.LastHandshake
		peers[i].TransferRX = stat.TransferRX
		peers[i].TransferTX = stat.TransferTX
		if stat.Endpoint != "" {
			peers[i].LastEndpoint = stat.Endpoint
		}
	}
	return peers
}

func (c *PeersController) CreatePeer(w http.ResponseWriter, r *http.Request) {

	var req types.CreatePeer
	decode := json.NewDecoder(r.Body)
	decode.DisallowUnknownFields()

	if err := decode.Decode(&req); err != nil {
		utils.WriteJson(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON payload"})
		return
	}

	clientConfig, err := c.Service.CreatePeer(req, req.Passphrase)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, services.ErrInvalidPublicKey):
			status = http.StatusBadRequest
		case errors.Is(err, db.ErrPublicKeyExists):
			status = http.StatusConflict
		}
		utils.WriteJson(w, status, map[string]string{"error": err.Error()})
		return
	}

	utils.WriteJson(w, http.StatusCreated, map[string]any{
		"message":       "peer created",
		"client_config": clientConfig,
	})
}

func (c *PeersController) StreamLiveStats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	ctx := r.Context()

	var wgClient *wgctrl.Client
	if os.Getenv("APP_ENV") != "dev" {
		client, err := wgctrl.New()
		if err != nil {
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", err.Error())
			flusher.Flush()
			return
		}
		defer client.Close()
		wgClient = client
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	writeStats := func() bool {
		stats, err := c.Service.GetLiveStats(wgClient)
		if err != nil {
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", err.Error())
			flusher.Flush()
			return false
		}

		jsonData, err := json.Marshal(stats)
		if err != nil {
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", "Failed to marshal stats")
			flusher.Flush()
			return false
		}

		fmt.Fprintf(w, "data: %s\n\n", string(jsonData))
		flusher.Flush()
		return true
	}

	if !writeStats() {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !writeStats() {
				return
			}
		}
	}
}

func (c *PeersController) RevokePeer(w http.ResponseWriter, r *http.Request) {
	publicKey := r.PathValue("publicKey")
	if publicKey == "" {
		utils.WriteError(w, http.StatusBadRequest, "Public key is required")
		return
	}

	err := c.Service.RevokePeer(publicKey)
	if err != nil {
		utils.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusOK, map[string]string{"message": "Peer revoked successfully"})
}

func (c *PeersController) GetAllPeers(w http.ResponseWriter, r *http.Request) {
	peers, err := c.Service.Repo.GetAllPeers()
	if err != nil {
		utils.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	utils.WriteJson(w, http.StatusOK, map[string]any{"peers": c.mergeLiveStats(peers)})
}

func (c *PeersController) GetUserPeers(w http.ResponseWriter, r *http.Request) {
	userIdStr := r.PathValue("id")
	userId, err := strconv.Atoi(userIdStr)
	if err != nil {
		utils.WriteError(w, http.StatusBadRequest, "Invalid user ID")
		return
	}

	peers, err := c.Service.Repo.GetPeersByUserID(userId)
	if err != nil {
		utils.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusOK, map[string]any{"peers": c.mergeLiveStats(peers)})
}

func (c *PeersController) GetPeerConfig(w http.ResponseWriter, r *http.Request) {
	publicKey := r.PathValue("publicKey")
	if publicKey == "" {
		utils.WriteError(w, http.StatusBadRequest, "Public key is required")
		return
	}

	configString, err := c.Service.GetPeerConfigString(publicKey)
	if err != nil {
		utils.WriteError(w, http.StatusNotFound, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusOK, map[string]string{
		"config": configString,
	})
}
