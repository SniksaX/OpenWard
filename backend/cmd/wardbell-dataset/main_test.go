package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunWritesDatasetAndPrintsTable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	var stdout bytes.Buffer
	if err := run([]string{"--seed", "3", "--per-family", "6", "--out", dir}, &stdout); err != nil {
		t.Fatalf("run: %v", err)
	}
	for _, name := range []string{"train.jsonl", "val.jsonl", "test.jsonl", "manifest.json"} {
		if info, err := os.Stat(filepath.Join(dir, name)); err != nil || info.Size() == 0 {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, want := range []string{"stolen_key_new_endpoint", "send_direct", "not measurements"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stdout is missing %q:\n%s", want, stdout.String())
		}
	}
	if err := run([]string{"--out", dir}, &stdout); err == nil {
		t.Fatal("run overwrote an existing dataset")
	}
}

func TestRunRejectsBadArguments(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	for name, args := range map[string][]string{
		"missing out":        {},
		"per-family too low": {"--out", out, "--per-family", "1"},
		"family twice":       {"--out", out, "--test", "stolen_key_new_endpoint,laptop_sleep"},
		"unknown family":     {"--out", out, "--val", "made_up"},
		"empty item":         {"--out", out, "--train", "laptop_sleep,,server_pings_user"},
		"extra argument":     {"--out", out, "extra"},
		"unknown flag":       {"--out", out, "--nope"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout bytes.Buffer
			if err := run(args, &stdout); err == nil {
				t.Fatal("run() error = nil, want error")
			}
			if _, err := os.Stat(filepath.Join(out, "train.jsonl")); err == nil {
				t.Fatal("a rejected run wrote files")
			}
		})
	}
}
