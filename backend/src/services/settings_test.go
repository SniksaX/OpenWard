package services

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openward/src/db"
)

func TestValidateSettingURL(t *testing.T) {
	valid := []string{
		"",
		"http://example.com",
		"https://example.com/path?q=1",
		"https://10.200.200.20:3000/",
		"http://localhost:9090/",
	}
	for _, value := range valid {
		if _, reasons := ValidateSettingValue(SettingGrafanaURL, value); len(reasons) != 0 {
			t.Fatalf("valid URL %q rejected: %v", value, reasons)
		}
	}
	invalid := []string{
		"ftp://example.com",
		"example.com",
		"//example.com",
		"http://",
		"http://user:pass@example.com",
		"http://user@example.com",
		"http://example.com/a b",
		"http://example.com:99999",
		"http://example.com:0",
		"http://example.com:bad",
		"javascript:alert(1)",
		"https://example.com/" + strings.Repeat("a", 2040),
	}
	for _, value := range invalid {
		if _, reasons := ValidateSettingValue(SettingGrafanaURL, value); len(reasons) == 0 {
			t.Fatalf("invalid URL %q accepted", value)
		}
	}
}

func TestValidateSettingMetricsAllowedIPs(t *testing.T) {
	if value, reasons := ValidateSettingValue(SettingMetricsAllowedIPs, " 10.200.200.20,10.200.200.60 "); value != "10.200.200.20,10.200.200.60" || len(reasons) != 0 {
		t.Fatalf("valid allowlist = %q reasons=%v", value, reasons)
	}
	_, reasons := ValidateSettingValue(SettingMetricsAllowedIPs, "10.200.200.20,10.200.200.5,10.200.200.20,10.200.200.20/32,not-an-ip")
	if len(reasons) != 4 {
		t.Fatalf("reasons = %v, want 4 per-entry reasons", reasons)
	}
	entries := make([]string, 0, 17)
	for octet := 16; octet <= 32; octet++ {
		entries = append(entries, "10.200.200."+itoa(octet))
	}
	_, reasons = ValidateSettingValue(SettingMetricsAllowedIPs, strings.Join(entries, ","))
	if len(reasons) != 1 || !strings.Contains(reasons[0], "more than 16") {
		t.Fatalf("cap reasons = %v, want one cap reason", reasons)
	}
}

func itoa(value int) string {
	if value < 10 {
		return string(rune('0' + value))
	}
	return string(rune('0'+value/10)) + string(rune('0'+value%10))
}

func TestEffectiveSettingPrecedence(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "settings-service.db"))
	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer app.SQL.Close()
	if err := app.Settings.CreateTable(); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	t.Setenv("METRICS_ALLOWED_IPS", "10.200.200.30")
	view, err := EffectiveSetting(app.Settings, SettingMetricsAllowedIPs)
	if err != nil || view.Value != "10.200.200.30" || view.Source != SettingSourceEnv {
		t.Fatalf("env fallback = %+v err=%v", view, err)
	}
	view, err = EffectiveSetting(app.Settings, SettingGrafanaURL)
	if err != nil || view.Value != "" || view.Source != SettingSourceDefault {
		t.Fatalf("URL default = %+v err=%v", view, err)
	}
	if _, err := app.Settings.Upsert(SettingMetricsAllowedIPs, "10.200.200.20", "admin", nowForTest()); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	view, err = EffectiveSetting(app.Settings, SettingMetricsAllowedIPs)
	if err != nil || view.Value != "10.200.200.20" || view.Source != SettingSourceDB {
		t.Fatalf("db precedence = %+v err=%v", view, err)
	}
}

func nowForTest() time.Time { return time.Unix(1800000000, 0) }
