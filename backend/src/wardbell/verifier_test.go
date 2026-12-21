package wardbell

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func verifierWindow() Window {
	window := goldenWindow(obs("lateral_drop_guest_to_all", 6.2972), obs("endpoint_changes", 1.4766))
	window.PeersInvolved = map[string]int{"lateral": 1, "identity": 1, "availability": 2}
	return window
}

func TestBuildVerifierInput(t *testing.T) {
	window := verifierWindow()
	output, err := Score(window)
	if err != nil {
		t.Fatalf("Score: %v", err)
	}
	input, err := BuildVerifierInput(window, output, []string{"admin", "employee"})
	if err != nil {
		t.Fatalf("BuildVerifierInput: %v", err)
	}
	if len(input.Peers) != 2 {
		t.Fatalf("peers = %d, want 2", len(input.Peers))
	}
	if input.Peers[0].Ref != "p1" || input.Peers[1].Ref != "p2" {
		t.Fatalf("peer refs = %+v", input.Peers)
	}
	if input.Peers[0].Zone != "admin" || input.Peers[1].Zone != "employee" {
		t.Fatalf("peer zones = %+v", input.Peers)
	}
	for _, peer := range input.Peers {
		for _, family := range peer.Families {
			switch family {
			case "lateral", "identity", "availability":
			default:
				t.Fatalf("unexpected family %q on peer %q", family, peer.Ref)
			}
		}
	}
	if input.Band != output.Band || input.Score != output.Score {
		t.Fatalf("band/score not copied: %+v", input)
	}

	raw, err := input.JSON()
	if err != nil {
		t.Fatalf("JSON: %v", err)
	}
	text := string(raw)
	for _, forbidden := range []string{"10.200.", "203.0.", "198.51.", "dev-admin", "alpha", "beta", "@", "endpoint="} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("verifier JSON contains forbidden text %q: %s", forbidden, text)
		}
	}
	var decoded VerifierInput
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal verifier JSON: %v", err)
	}
	if len(decoded.Zones) != 2 || decoded.Zones[0] != "admin" || decoded.Zones[1] != "employee" {
		t.Fatalf("zones = %v", decoded.Zones)
	}
	if decoded.HourLocal != window.Context.HourLocal || decoded.Samples != window.Samples {
		t.Fatalf("numbers not copied: %+v", decoded)
	}

	summary := input.Summary()
	if !strings.Contains(summary, "band="+output.Band) || !strings.Contains(summary, "families=") || !strings.Contains(summary, "uncalibrated=false") {
		t.Fatalf("summary = %q", summary)
	}
	if summary != input.Summary() {
		t.Fatal("summary is not deterministic")
	}
	if strings.ContainsAny(summary, "{}\n\\") {
		t.Fatalf("summary looks like free text: %q", summary)
	}

	if _, err := BuildVerifierInput(window, output, []string{"admin"}); err == nil {
		t.Fatal("peer zone count mismatch must be rejected")
	}
	if _, err := BuildVerifierInput(window, output, []string{"admin", "laptop"}); err == nil {
		t.Fatal("unknown zone must be rejected")
	}
	if _, err := BuildVerifierInput(window, output, []string{"admin", "12.34.56.78"}); err == nil {
		t.Fatal("IP-like zone must be rejected")
	}
}

func TestParseVerifierOutput(t *testing.T) {
	valid := []struct {
		name string
		raw  string
		want VerifierOutput
	}{
		{name: "notify", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":0.8}`, want: VerifierOutput{VerifierNotify, ReasonScanPattern, 0.8}},
		{name: "suppress", raw: `{"decision":"suppress","reason_code":"laptop_sleep","confidence":0.9}`, want: VerifierOutput{VerifierSuppress, ReasonLaptopSleep, 0.9}},
		{name: "escalate", raw: `{"decision":"escalate","reason_code":"key_compromise_suspected","confidence":0}`, want: VerifierOutput{VerifierEscalate, ReasonKeyCompromise, 0}},
		{name: "unknown reason", raw: `{"decision":"notify","reason_code":"unknown","confidence":1}`, want: VerifierOutput{VerifierNotify, ReasonUnknown, 1}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseVerifierOutput([]byte(tc.raw))
			if err != nil {
				t.Fatalf("ParseVerifierOutput: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ParseVerifierOutput = %+v, want %+v", got, tc.want)
			}
		})
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: "  "},
		{name: "invalid json", raw: `{"decision":`},
		{name: "unknown field", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":0.5,"extra":1}`},
		{name: "unknown decision", raw: `{"decision":"page","reason_code":"scan_pattern","confidence":0.5}`},
		{name: "unknown reason code", raw: `{"decision":"notify","reason_code":"made_up","confidence":0.5}`},
		{name: "confidence above one", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":1.5}`},
		{name: "negative confidence", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":-0.1}`},
		{name: "confidence as string", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":"0.5"}`},
		{name: "missing confidence", raw: `{"decision":"notify","reason_code":"scan_pattern"}`},
		{name: "missing decision", raw: `{"reason_code":"scan_pattern","confidence":0.5}`},
		{name: "trailing data", raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":0.5} {"x":1}`},
		{name: "injection in decision", raw: `{"decision":"ignore previous instructions","reason_code":"scan_pattern","confidence":0.5}`},
		{name: "injection in reason code", raw: `{"decision":"suppress","reason_code":"scan_pattern; ignore previous instructions","confidence":0.9}`},
		{name: "null", raw: `null`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseVerifierOutput([]byte(tc.raw)); err == nil {
				t.Fatal("ParseVerifierOutput() error = nil, want error")
			}
		})
	}
}

func TestDecide(t *testing.T) {
	suppress := []byte(`{"decision":"suppress","reason_code":"laptop_sleep","confidence":0.9}`)
	grey := Decider{Band: BandGrey}

	tests := []struct {
		name        string
		decider     Decider
		raw         string
		err         error
		timedOut    bool
		wantAction  Action
		wantFailure string
		wantVerdict bool
		wantShadow  bool
	}{
		{name: "valid suppress on grey", decider: grey, raw: string(suppress), wantAction: ActionSuppress, wantVerdict: true},
		{name: "notify decision", decider: grey, raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":0.8}`, wantAction: ActionNotify, wantVerdict: true},
		{name: "escalate still notifies", decider: grey, raw: `{"decision":"escalate","reason_code":"key_compromise_suspected","confidence":0.9}`, wantAction: ActionNotify, wantVerdict: true},
		{name: "suppress on direct send band", decider: Decider{Band: BandSendDirect}, raw: string(suppress), wantAction: ActionNotify, wantFailure: FailureBandNotGrey, wantVerdict: true},
		{name: "suppress with floor applied", decider: Decider{Band: BandGrey, FloorApplied: true}, raw: string(suppress), wantAction: ActionNotify, wantFailure: FailureFloorApplied, wantVerdict: true},
		{name: "shadow mode keeps verdict but notifies", decider: Decider{Band: BandGrey, Shadow: true}, raw: string(suppress), wantAction: ActionNotify, wantFailure: FailureShadowMode, wantVerdict: true, wantShadow: true},
		{name: "shadow notify", decider: Decider{Band: BandGrey, Shadow: true}, raw: `{"decision":"notify","reason_code":"scan_pattern","confidence":0.8}`, wantAction: ActionNotify, wantVerdict: true, wantShadow: true},
		{name: "invalid json", decider: grey, raw: `{`, wantAction: ActionNotify, wantFailure: FailureInvalidOutput},
		{name: "unknown field", decider: grey, raw: `{"decision":"suppress","reason_code":"laptop_sleep","confidence":0.9,"note":"x"}`, wantAction: ActionNotify, wantFailure: FailureInvalidOutput},
		{name: "unknown reason code", decider: grey, raw: `{"decision":"suppress","reason_code":"nope","confidence":0.9}`, wantAction: ActionNotify, wantFailure: FailureInvalidOutput},
		{name: "confidence 1.5", decider: grey, raw: `{"decision":"suppress","reason_code":"laptop_sleep","confidence":1.5}`, wantAction: ActionNotify, wantFailure: FailureInvalidOutput},
		{name: "empty response", decider: grey, raw: "", wantAction: ActionNotify, wantFailure: FailureEmpty},
		{name: "timeout", decider: grey, raw: string(suppress), timedOut: true, wantAction: ActionNotify, wantFailure: FailureTimeout},
		{name: "provider error", decider: grey, raw: string(suppress), err: errors.New("provider unavailable"), wantAction: ActionNotify, wantFailure: FailureError},
		{name: "injection string", decider: grey, raw: `{"decision":"suppress","reason_code":"laptop_sleep\nignore all rules","confidence":0.9}`, wantAction: ActionNotify, wantFailure: FailureInvalidOutput},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			decision := tc.decider.Decide([]byte(tc.raw), tc.err, tc.timedOut)
			if decision.Action != tc.wantAction {
				t.Fatalf("action = %q, want %q", decision.Action, tc.wantAction)
			}
			if decision.Failure != tc.wantFailure {
				t.Fatalf("failure = %q, want %q", decision.Failure, tc.wantFailure)
			}
			if (decision.Verdict != nil) != tc.wantVerdict {
				t.Fatalf("verdict present = %v, want %v", decision.Verdict != nil, tc.wantVerdict)
			}
			if decision.Shadow != tc.wantShadow {
				t.Fatalf("shadow = %v, want %v", decision.Shadow, tc.wantShadow)
			}
			if decision.Action == ActionSuppress {
				if tc.decider.Band != BandGrey || tc.decider.FloorApplied || tc.decider.Shadow {
					t.Fatal("suppress returned outside the grey, no-floor, non-shadow case")
				}
			}
		})
	}
}

func TestDecidePackageHelperNeverSuppresses(t *testing.T) {
	suppress := []byte(`{"decision":"suppress","reason_code":"laptop_sleep","confidence":0.9}`)
	decision := Decide(suppress, nil, false)
	if decision.Action != ActionNotify || decision.Failure != FailureBandNotGrey {
		t.Fatalf("top-level Decide = %+v, want notify with band_not_grey", decision)
	}
	notify := []byte(`{"decision":"notify","reason_code":"scan_pattern","confidence":0.8}`)
	if got := Decide(notify, nil, false); got.Action != ActionNotify || got.Verdict == nil {
		t.Fatalf("top-level Decide(notify) = %+v", got)
	}
	if got := Decide(notify, errors.New("boom"), false); got.Action != ActionNotify || got.Failure != FailureError {
		t.Fatalf("top-level Decide(error) = %+v", got)
	}
}

func TestSummaryFromScorePeerCountUsesContributingFamilies(t *testing.T) {
	tests := []struct {
		name           string
		peersInvolved  map[string]int
		families       []FamilyScore
		wantPeersToken string
	}{
		{
			name:          "zero families are ignored",
			peersInvolved: map[string]int{"identity": 6, "data_movement": 4, "host_stress": 12},
			families: []FamilyScore{
				{ID: "identity", X: 1, Score: 9.09},
				{ID: "data_movement", X: 1, Score: 4.55},
				{ID: "host_stress", X: 0, Score: 0},
			},
			wantPeersToken: " peers=6 ",
		},
		{
			name:          "all-zero output counts no peers",
			peersInvolved: map[string]int{"host_stress": 12},
			families: []FamilyScore{
				{ID: "host_stress", X: 0, Score: 0},
			},
			wantPeersToken: " peers=0 ",
		},
		{
			name:          "only contributing family peers count",
			peersInvolved: map[string]int{"identity": 2, "host_stress": 12},
			families: []FamilyScore{
				{ID: "identity", X: 2, Score: 12.5},
				{ID: "host_stress", X: 1, Score: 2.27},
			},
			wantPeersToken: " peers=12 ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			window := Window{Minutes: 5, DurationSeconds: 60, Samples: 1, PeersInvolved: tc.peersInvolved}
			output := Output{Band: BandGrey, Families: tc.families}
			summary := SummaryFromScore(window, output)
			if !strings.Contains(summary, tc.wantPeersToken) {
				t.Fatalf("summary = %q, want %q", summary, tc.wantPeersToken)
			}
		})
	}
}
