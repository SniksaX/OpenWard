package services

import (
	"strings"
	"testing"

	"openward/src/types"
)

func TestValidateCreatePeerName(t *testing.T) {
	ascii100 := strings.Repeat("a", 100)
	ascii101 := strings.Repeat("a", 101)
	// 60 accented runes are 120 UTF-8 bytes: the 100 limit is now characters
	// (runes), not bytes, so this is accepted where the old byte check rejected it.
	accented60 := strings.Repeat("é", 60)
	accented101 := strings.Repeat("é", 101)

	tests := []struct {
		name     string
		peerName string
		wantErr  bool
	}{
		{name: "accepts spaces", peerName: "iPhone de Siraj", wantErr: false},
		{name: "accepts accents", peerName: "Éloïse-PC", wantErr: false},
		{name: "accepts dot underscore digits", peerName: "srv_01.prod", wantErr: false},
		{name: "accepts single character", peerName: "a", wantErr: false},
		{name: "accepts exactly 100 ascii characters", peerName: ascii100, wantErr: false},
		{name: "accepts 60 accented characters (120 bytes)", peerName: accented60, wantErr: false},
		{name: "rejects empty", peerName: "", wantErr: true},
		{name: "rejects newline", peerName: "\n", wantErr: true},
		{name: "rejects carriage return", peerName: "\r", wantErr: true},
		{name: "rejects config injection payload", peerName: "x\n[Interface]\nPostUp = id", wantErr: true},
		{name: "rejects tab", peerName: "\t", wantErr: true},
		{name: "rejects slash", peerName: "bad/name", wantErr: true},
		{name: "rejects backslash", peerName: `bad\name`, wantErr: true},
		{name: "rejects semicolon", peerName: "bad;name", wantErr: true},
		{name: "rejects equals sign", peerName: "bad=name", wantErr: true},
		{name: "rejects hash", peerName: "bad#name", wantErr: true},
		{name: "rejects 101 ascii characters", peerName: ascii101, wantErr: true},
		{name: "rejects 101 accented characters", peerName: accented101, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCreatePeer(types.CreatePeer{
				Name:        tc.peerName,
				DeviceType:  types.Desktop,
				NetworkRole: types.RoleGuest,
			})
			if tc.wantErr && err == nil {
				t.Fatalf("validateCreatePeer(%q) = nil, want error", tc.peerName)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateCreatePeer(%q) = %v, want nil", tc.peerName, err)
			}
		})
	}
}
