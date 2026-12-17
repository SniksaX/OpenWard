package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSettingsUpsertAuditAndRecent(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "settings.db"))
	app, err := InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	defer app.SQL.Close()
	if err := app.Settings.CreateTable(); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}

	at := time.Unix(1800000000, 0)
	old, err := app.Settings.Upsert("metrics_allowed_ips", "10.200.200.20", "admin", at)
	if err != nil {
		t.Fatalf("first Upsert: %v", err)
	}
	if old != nil {
		t.Fatalf("first old_value = %q, want nil", *old)
	}
	old, err = app.Settings.Upsert("metrics_allowed_ips", "10.200.200.21", "root", at.Add(time.Minute))
	if err != nil {
		t.Fatalf("second Upsert: %v", err)
	}
	if old == nil || *old != "10.200.200.20" {
		t.Fatalf("second old_value = %v, want 10.200.200.20", old)
	}

	setting, ok, err := app.Settings.Get("metrics_allowed_ips")
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if setting.Value != "10.200.200.21" || setting.UpdatedBy != "root" || setting.UpdatedAt != at.Add(time.Minute).Unix() {
		t.Fatalf("setting = %+v", setting)
	}
	if _, ok, err := app.Settings.Get("missing"); err != nil || ok {
		t.Fatalf("missing Get: ok=%v err=%v", ok, err)
	}
	list, err := app.Settings.List()
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %+v err=%v", list, err)
	}

	events, err := app.Settings.RecentEvents(20)
	if err != nil {
		t.Fatalf("RecentEvents: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].Actor != "root" || events[0].Key != "metrics_allowed_ips" || events[0].At != at.Add(time.Minute).Unix() {
		t.Fatalf("newest event = %+v", events[0])
	}
	if events[0].OldValue == nil || *events[0].OldValue != "10.200.200.20" || events[0].NewValue == nil || *events[0].NewValue != "10.200.200.21" {
		t.Fatalf("newest values = %+v", events[0])
	}
	if events[1].OldValue != nil || events[1].NewValue == nil || *events[1].NewValue != "10.200.200.20" {
		t.Fatalf("oldest event = %+v", events[1])
	}
	limited, err := app.Settings.RecentEvents(1)
	if err != nil || len(limited) != 1 || limited[0].Actor != "root" {
		t.Fatalf("RecentEvents(1) = %+v err=%v", limited, err)
	}
}
