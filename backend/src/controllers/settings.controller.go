package controllers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"openward/src/db"
	"openward/src/middlewares"
	"openward/src/services"
	"openward/src/utils"
)

const maxSettingsBodyBytes = 8 * 1024

// SettingsController serves the admin-only settings API.
type SettingsController struct {
	Repo      *db.SettingsRepo
	Allowlist *middlewares.MetricsAllowlist
	Now       func() time.Time
}

type settingsAuditEntry struct {
	ID       int64   `json:"id"`
	Key      string  `json:"key"`
	OldValue *string `json:"old_value"`
	NewValue *string `json:"new_value"`
	Actor    string  `json:"actor"`
	At       int64   `json:"at"`
}

type updateSettingRequest struct {
	Value *string `json:"value"`
}

func (c *SettingsController) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// GetAll returns the effective settings and the last 20 audit entries.
func (c *SettingsController) GetAll(w http.ResponseWriter, r *http.Request) {
	if c.Repo == nil {
		utils.WriteError(w, http.StatusInternalServerError, "settings store is unavailable")
		return
	}
	settings := make(map[string]services.SettingView, len(services.SettingKeys))
	for _, key := range services.SettingKeys {
		view, err := services.EffectiveSetting(c.Repo, key)
		if err != nil {
			utils.WriteError(w, http.StatusInternalServerError, "failed to read settings")
			return
		}
		settings[key] = view
	}
	events, err := c.Repo.RecentEvents(20)
	if err != nil {
		utils.WriteError(w, http.StatusInternalServerError, "failed to read settings audit")
		return
	}
	audit := make([]settingsAuditEntry, 0, len(events))
	for _, event := range events {
		audit = append(audit, settingsAuditEntry{
			ID:       event.ID,
			Key:      event.Key,
			OldValue: event.OldValue,
			NewValue: event.NewValue,
			Actor:    event.Actor,
			At:       event.At,
		})
	}
	utils.WriteJson(w, http.StatusOK, map[string]any{
		"settings": settings,
		"audit":    audit,
	})
}

// Update validates and stores one whitelisted setting and writes one audit row
// in the same transaction. A successful metrics_allowed_ips update refreshes
// the metrics middleware's in-memory allowlist without a restart.
func (c *SettingsController) Update(w http.ResponseWriter, r *http.Request) {
	if c.Repo == nil {
		utils.WriteError(w, http.StatusInternalServerError, "settings store is unavailable")
		return
	}
	key := r.PathValue("key")
	if !services.IsSettingKey(key) {
		utils.WriteError(w, http.StatusBadRequest, "unknown setting")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request updateSettingRequest
	if err := decoder.Decode(&request); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			utils.WriteError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		utils.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		utils.WriteError(w, http.StatusBadRequest, "Invalid JSON payload")
		return
	}
	if request.Value == nil {
		utils.WriteError(w, http.StatusBadRequest, "value is required")
		return
	}

	normalized, reasons := services.ValidateSettingValue(key, *request.Value)
	if len(reasons) > 0 {
		utils.WriteJson(w, http.StatusBadRequest, map[string]any{
			"error":   "invalid setting value",
			"reasons": reasons,
		})
		return
	}

	actor, _ := r.Context().Value(middlewares.CtxUsername).(string)
	if actor == "" {
		actor = "unknown"
	}
	if _, err := c.Repo.Upsert(key, normalized, actor, c.now()); err != nil {
		utils.WriteError(w, http.StatusInternalServerError, "failed to save setting")
		return
	}
	if key == services.SettingMetricsAllowedIPs && c.Allowlist != nil {
		outcome := middlewares.EvaluateMetricsAllowedIPs(normalized)
		c.Allowlist.Set(outcome.Allowed)
	}
	utils.WriteJson(w, http.StatusOK, map[string]string{
		"key":    key,
		"value":  normalized,
		"source": services.SettingSourceDB,
	})
}
