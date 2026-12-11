package main

import "testing"

func TestVersionDefault(t *testing.T) {
	if version != "dev" {
		t.Fatalf("version = %q, want %q without -ldflags", version, "dev")
	}
}

func TestShowVersionFlag(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{name: "single dash", args: []string{"-version"}, want: true},
		{name: "double dash", args: []string{"--version"}, want: true},
		{name: "no arguments", args: nil, want: false},
		{name: "other flag", args: []string{"-help"}, want: false},
		{name: "version among arguments", args: []string{"-version", "extra"}, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := showVersion(tc.args); got != tc.want {
				t.Fatalf("showVersion(%v) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}
