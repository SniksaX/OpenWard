package firewall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"openward/src/db"
	"openward/src/services"
)

func TestRulesMatchGeneratedConfig(t *testing.T) {
	t.Setenv("APP_ENV", "dev")
	configPath := filepath.Join(t.TempDir(), "wg0.conf")
	t.Setenv("WG_CONFIG_PATH", configPath)
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "drift.db"))

	app, err := db.InitDB()
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = app.SQL.Close() })
	if err := app.Users.CreateTable(); err != nil {
		t.Fatalf("users CreateTable: %v", err)
	}
	if err := app.Peers.CreateTable(); err != nil {
		t.Fatalf("peers CreateTable: %v", err)
	}
	if err := services.SyncWgConfig(app.Peers); err != nil {
		t.Fatalf("SyncWgConfig: %v", err)
	}

	body, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read generated config: %v", err)
	}

	matched := make(map[string]int, len(rules))
	dropLines := 0
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "PostUp = iptables -I FORWARD ") {
			continue
		}
		if !strings.Contains(line, " -j DROP") {
			continue
		}
		dropLines++
		source, destination := postUpRanges(line)
		rule, ok := lookupRule(source, destination)
		if !ok {
			t.Fatalf("generated rule has no firewall table entry: %q (src=%q dst=%q)", line, source, destination)
		}
		matched[rule.ID]++
	}

	if dropLines != len(rules) {
		t.Fatalf("generated DROP rules = %d, want %d", dropLines, len(rules))
	}
	if len(matched) != len(rules) {
		t.Fatalf("matched rule ids = %d, want %d: %v", len(matched), len(rules), matched)
	}
	for _, rule := range rules {
		if matched[rule.ID] != 1 {
			t.Fatalf("rule %q matched %d times in the generated config, want 1", rule.ID, matched[rule.ID])
		}
	}
}

func postUpRanges(line string) (string, string) {
	fields := strings.Fields(line)
	var source, destination string
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "--src-range":
			if i+1 < len(fields) {
				source = fields[i+1]
				i++
			}
		case "--dst-range":
			if i+1 < len(fields) {
				destination = fields[i+1]
				i++
			}
		case "-d":
			if i+1 < len(fields) {
				destination = fields[i+1]
				i++
			}
		}
	}
	return source, destination
}
