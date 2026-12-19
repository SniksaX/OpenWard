package controllers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"openward/src/db"
	"openward/src/metrics"
	"openward/src/middlewares"
	"openward/src/services"
	"openward/src/types"
	"openward/src/utils"
)

// maxUnauthBodyBytes caps request bodies on routes that are reachable without a
// JWT (POST /api/auth/claim and POST /api/login).
const maxUnauthBodyBytes = 1 << 20 // 1 MiB

// limitUnauthBody wraps r.Body with http.MaxBytesReader so an oversized request
// body is rejected with 413 instead of being read without bound.
func limitUnauthBody(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxUnauthBodyBytes)
}

func bodyTooLarge(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

type UsersController struct {
	Repo      *db.UsersRepo
	PeersRepo *db.PeersRepo
	DB        *sql.DB
}

func (c *UsersController) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req types.CreateUserCred
	decode := json.NewDecoder(r.Body)
	decode.DisallowUnknownFields()

	if err := decode.Decode(&req); err != nil {
		utils.WriteJson(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := services.CreateUser(req, c.Repo); err != nil {
		utils.WriteJson(w, http.StatusBadRequest, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusCreated, map[string]string{"message": "user created"})
}

func (c *UsersController) Login(w http.ResponseWriter, r *http.Request) {
	limitUnauthBody(w, r)
	var req types.GetUserCred
	decode := json.NewDecoder(r.Body)
	decode.DisallowUnknownFields()

	if err := decode.Decode(&req); err != nil {
		if bodyTooLarge(err) {
			utils.WriteError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		utils.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}

	token, err := services.AuthenticateUser(req, c.Repo)
	if err != nil {
		metrics.RecordLoginFailure()
		utils.WriteError(w, http.StatusUnauthorized, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusOK, map[string]string{
		"message": "Login successful",
		"token":   token,
	})
}

// Logout revokes every token issued to the caller, including the one used for
// this request, and returns 204.
func (c *UsersController) Logout(w http.ResponseWriter, r *http.Request) {
	userID, ok := r.Context().Value(middlewares.CtxUserID).(int)
	if !ok {
		utils.WriteError(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if err := services.RevokeUserTokens(userID, c.Repo); err != nil {
		utils.WriteError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *UsersController) GetAllUsers(w http.ResponseWriter, r *http.Request) {
	users, err := c.Repo.GetAllUsers()
	if err != nil {
		utils.WriteError(w, http.StatusInternalServerError, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusOK, users)
}

func (c *UsersController) Identify(w http.ResponseWriter, r *http.Request) {
	host := utils.ClientIP(r)

	peer, err := c.PeersRepo.GetPeerByIP(host)
	if err != nil {
		utils.WriteError(w, http.StatusNotFound, "no active peer found for your IP address")
		return
	}

	if peer.UserID != nil {
		utils.WriteJson(w, http.StatusOK, map[string]interface{}{
			"status":  "claimed",
			"user_id": *peer.UserID,
			"peer_id": peer.ID,
		})
		return
	}

	utils.WriteJson(w, http.StatusOK, map[string]interface{}{
		"status":  "unclaimed",
		"peer_id": peer.ID,
	})
}

func (c *UsersController) ClaimAccount(w http.ResponseWriter, r *http.Request) {
	limitUnauthBody(w, r)
	var req types.ClaimRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		if bodyTooLarge(err) {
			utils.WriteError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		utils.WriteError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	host := utils.ClientIP(r)

	token, err := services.ClaimAccount(req, host, c.Repo, c.PeersRepo, c.DB)
	if err != nil {
		utils.WriteError(w, http.StatusForbidden, err.Error())
		return
	}

	utils.WriteJson(w, http.StatusCreated, map[string]string{
		"message": "Account claimed successfully",
		"token":   token,
	})
}
