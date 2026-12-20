package wardbell

import (
	"math"
	"strings"
	"testing"
)

func TestDefaultConfigIsValid(t *testing.T) {
	cfg, err := LoadConfig(defaultConfigJSON)
	if err != nil {
		t.Fatalf("LoadConfig(default): %v", err)
	}
	if len(cfg.FamilyOrder) != 6 {
		t.Fatalf("families = %d, want 6", len(cfg.FamilyOrder))
	}
	sum := 0.0
	for _, family := range cfg.FamilyOrder {
		sum += cfg.Weights[family]
	}
	if sum != 100 {
		t.Fatalf("weight sum = %v, want 100", sum)
	}
}

func TestLoadConfigRejectsStrictJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "unknown field", raw: strings.Replace(string(defaultConfigJSON), "{", `{"unknown": true,`, 1)},
		{name: "invalid json", raw: "{"},
		{name: "trailing data", raw: string(defaultConfigJSON) + " {}"},
		{name: "empty", raw: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := LoadConfig([]byte(tc.raw)); err == nil {
				t.Fatal("LoadConfig() error = nil, want error")
			}
		})
	}
}

func TestConfigValidationFailures(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "placeholders false", mutate: func(c *Config) { c.Placeholders = false }},
		{name: "weights do not sum to 100", mutate: func(c *Config) { c.Weights["isolation_breach"] = 34 }},
		{name: "negative weight", mutate: func(c *Config) { c.Weights["lateral"] = -20 }},
		{name: "zero weight", mutate: func(c *Config) { c.Weights["host_stress"] = 0 }},
		{name: "duplicate signal", mutate: func(c *Config) { c.Families["lateral"] = append(c.Families["lateral"], "mirror_drop_server_to_admin") }},
		{name: "duplicate signal in same family", mutate: func(c *Config) { c.Families["lateral"] = append(c.Families["lateral"], "lateral_drop_guest_to_all") }},
		{name: "missing scale", mutate: func(c *Config) { delete(c.Scales, "rx_spike") }},
		{name: "unknown scale", mutate: func(c *Config) { c.Scales["bogus"] = 1 }},
		{name: "non-positive scale", mutate: func(c *Config) { c.Scales["rx_spike"] = 0 }},
		{name: "group for unknown signal", mutate: func(c *Config) { c.Groups["bogus"] = "endpoint_churn" }},
		{name: "invalid group name", mutate: func(c *Config) { c.Groups["endpoint_changes"] = "bad group" }},
		{name: "empty group name", mutate: func(c *Config) { c.Groups["rx_spike"] = "" }},
		{name: "zero idf floor", mutate: func(c *Config) { c.IDFFloorUncalibrated = 0 }},
		{name: "NaN idf floor", mutate: func(c *Config) { c.IDFFloorUncalibrated = math.NaN() }},
		{name: "infinite idf floor", mutate: func(c *Config) { c.IDFFloorUncalibrated = math.Inf(1) }},
		{name: "family order mismatch", mutate: func(c *Config) { c.FamilyOrder = c.FamilyOrder[:5] }},
		{name: "zero saturation", mutate: func(c *Config) { c.SaturationK = 0 }},
		{name: "bad band order", mutate: func(c *Config) { c.Bands.GreyBelow = c.Bands.IgnoreBelow }},
		{name: "infinite ignore band", mutate: func(c *Config) { c.Bands.IgnoreBelow = math.Inf(1) }},
		{name: "infinite grey band", mutate: func(c *Config) { c.Bands.GreyBelow = math.Inf(1) }},
		{name: "infinite floor threshold", mutate: func(c *Config) { c.Floors[0].XAbove = math.Inf(1) }},
		{name: "unknown floor family", mutate: func(c *Config) { c.Floors[0].Family = "bogus" }},
		{name: "unknown floor band", mutate: func(c *Config) { c.Floors[0].Band = "page" }},
		{name: "duplicate floor", mutate: func(c *Config) { c.Floors = append(c.Floors, c.Floors[0]) }},
		{name: "missing isolation floor", mutate: func(c *Config) { c.Floors = c.Floors[1:] }},
		{name: "floor signal not in family", mutate: func(c *Config) { c.Floors[1].Signals = append(c.Floors[1].Signals, "load_high") }},
		{name: "duplicate floor signal", mutate: func(c *Config) { c.Floors[1].Signals = append(c.Floors[1].Signals, "service_down") }},
		{name: "isolation floor restricted", mutate: func(c *Config) { c.Floors[0].Signals = []string{"mirror_drop_server_to_admin"} }},
		{name: "confidence weights do not sum to 1", mutate: func(c *Config) { c.Confidence.DurationWeight = 0.9 }},
		{name: "zero confidence full", mutate: func(c *Config) { c.Confidence.PeersFull = 0 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := DefaultConfig()
			if err != nil {
				t.Fatalf("DefaultConfig: %v", err)
			}
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate() error = nil, want error")
			}
		})
	}
}

func TestLoadConfigRejectsDuplicateJSONKeys(t *testing.T) {
	raw := string(defaultConfigJSON)
	marker := `"scales": {`
	index := strings.Index(raw, marker)
	if index < 0 {
		t.Fatal("embedded config has no scales section")
	}
	modified := raw[:index+len(marker)] + "\n    \"mirror_drop_server_to_admin\": 999," + raw[index+len(marker):]
	_, err := LoadConfig([]byte(modified))
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("LoadConfig duplicate scales key error = %v, want duplicate error", err)
	}
}

func TestDefaultGroups(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	if len(cfg.Groups) != 3 || cfg.Groups["endpoint_changes"] != "endpoint_churn" || cfg.Groups["new_endpoint"] != "endpoint_churn" || cfg.Groups["admin_desktop_new_endpoint"] != "endpoint_churn" {
		t.Fatalf("groups = %v, want endpoint_churn on endpoint_changes, new_endpoint and admin_desktop_new_endpoint only", cfg.Groups)
	}
	// DefaultConfig returns a copy: mutating Groups must not affect the next load.
	cfg.Groups["endpoint_changes"] = "mutated"
	again, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig second: %v", err)
	}
	if again.Groups["endpoint_changes"] != "endpoint_churn" {
		t.Fatalf("default groups leaked mutation: %v", again.Groups)
	}
}

func TestDefaultFloors(t *testing.T) {
	cfg, err := DefaultConfig()
	if err != nil {
		t.Fatalf("DefaultConfig: %v", err)
	}
	if len(cfg.Floors) != 4 {
		t.Fatalf("floors = %d, want 4", len(cfg.Floors))
	}
	wantFamilies := []string{"isolation_breach", "availability", "identity", "lateral"}
	for i, family := range wantFamilies {
		if cfg.Floors[i].Family != family {
			t.Fatalf("floor %d family = %q, want %q", i, cfg.Floors[i].Family, family)
		}
	}
	lateral := cfg.Floors[3]
	if lateral.Band != BandGrey || lateral.XAbove != 0.5 || len(lateral.Signals) != 0 {
		t.Fatalf("lateral floor = %+v, want grey at x_above 0.5 over the whole family", lateral)
	}
	for i := 0; i < 2; i++ {
		if cfg.Floors[i].Band != BandSendDirect {
			t.Fatalf("floor %d band = %q, want the send_direct floors first", i, cfg.Floors[i].Band)
		}
	}
}
