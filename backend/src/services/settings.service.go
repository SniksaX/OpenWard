package services

import (
	"net/url"
	"os"
	"strconv"
	"strings"

	"openward/src/db"
	"openward/src/middlewares"
)

// Settings keys and source names are closed.
const (
	SettingMetricsAllowedIPs = "metrics_allowed_ips"
	SettingGrafanaURL        = "grafana_url"
	SettingPrometheusURL     = "prometheus_url"
	SettingAlertmanagerURL   = "alertmanager_url"

	SettingSourceDB      = "db"
	SettingSourceEnv     = "env"
	SettingSourceDefault = "default"
)

// SettingKeys is the fixed order used by the settings API and UI.
var SettingKeys = []string{
	SettingMetricsAllowedIPs,
	SettingGrafanaURL,
	SettingPrometheusURL,
	SettingAlertmanagerURL,
}

// SettingView is one effective setting and where it came from.
type SettingView struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// IsSettingKey reports whether key is UI-editable.
func IsSettingKey(key string) bool {
	for _, candidate := range SettingKeys {
		if candidate == key {
			return true
		}
	}
	return false
}

// SettingEnvValue returns the environment fallback for a UI-editable key. Only
// metrics_allowed_ips has an environment form; the URL defaults are built by
// the browser from its current host and the observability ports.
func SettingEnvValue(key string) string {
	if key == SettingMetricsAllowedIPs {
		return strings.TrimSpace(os.Getenv("METRICS_ALLOWED_IPS"))
	}
	return ""
}

// EffectiveSetting resolves a setting with DB precedence, then env, then the
// empty default.
func EffectiveSetting(repo *db.SettingsRepo, key string) (SettingView, error) {
	if repo != nil {
		row, ok, err := repo.Get(key)
		if err != nil {
			return SettingView{}, err
		}
		if ok {
			return SettingView{Value: row.Value, Source: SettingSourceDB}, nil
		}
	}
	if env := SettingEnvValue(key); env != "" {
		return SettingView{Value: env, Source: SettingSourceEnv}, nil
	}
	return SettingView{Value: "", Source: SettingSourceDefault}, nil
}

// ValidateSettingValue validates a UI-editable setting and returns the
// normalized value and per-entry reasons. Unknown keys and invalid values are
// rejected.
func ValidateSettingValue(key, raw string) (string, []string) {
	value := strings.TrimSpace(raw)
	switch key {
	case SettingMetricsAllowedIPs:
		outcome := middlewares.EvaluateMetricsAllowedIPs(value)
		reasons := append([]string(nil), outcome.Rejected...)
		if outcome.Capped {
			reasons = append(reasons, "more than 16 entries; ignoring the rest")
		}
		if len(reasons) > 0 {
			return "", reasons
		}
		return value, nil
	case SettingGrafanaURL, SettingPrometheusURL, SettingAlertmanagerURL:
		if reasons := validateSettingURL(value); len(reasons) > 0 {
			return "", reasons
		}
		return value, nil
	default:
		return "", []string{"unknown setting"}
	}
}

func validateSettingURL(value string) []string {
	if value == "" {
		return nil
	}
	if len(value) > 2048 {
		return []string{"URL must be at most 2048 characters"}
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return []string{"URL must not contain whitespace"}
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return []string{"URL is not valid"}
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return []string{"URL must use http or https"}
	}
	if !parsed.IsAbs() || parsed.Host == "" || parsed.Hostname() == "" {
		return []string{"URL must be an absolute URL with a host"}
	}
	if parsed.User != nil {
		return []string{"URL must not contain credentials"}
	}
	if port := parsed.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return []string{"URL port must be between 1 and 65535"}
		}
	}
	return nil
}
