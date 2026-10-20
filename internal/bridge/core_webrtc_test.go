// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"encoding/json"
	"testing"

	"github.com/pion/webrtc/v4"
)

func TestCoreOpenMessageUsesExtensionProtocolFields(t *testing.T) {
	t.Parallel()
	payload, err := json.Marshal(coreOpenMessage{
		Type:       "open",
		Version:    1,
		SDP:        "sensitive-sdp",
		ICEServers: []string{"stun:stun.example:3478"},
		PublicIP:   "192.0.2.1",
		VideoCodec: "h264",
	})
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(payload, &value); err != nil {
		t.Fatal(err)
	}
	if value["type"] != "open" || value["video_codec"] != "h264" || value["public_ip"] != "192.0.2.1" {
		t.Fatalf("unexpected Core open message: %#v", value)
	}
	if _, exists := value["videoCodec"]; exists {
		t.Fatal("Core protocol fields must use snake_case")
	}
}

func TestCoreCandidatePreservesBrowserFieldNames(t *testing.T) {
	t.Parallel()
	mid := "0"
	line := uint16(2)
	fragment := "ufrag"
	payload, err := json.Marshal(coreCandidateMessage{
		Type: "ice-candidate",
		Candidate: webrtc.ICECandidateInit{
			Candidate:        "candidate:1",
			SDPMid:           &mid,
			SDPMLineIndex:    &line,
			UsernameFragment: &fragment,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Candidate map[string]any `json:"candidate"`
	}
	if err := json.Unmarshal(payload, &value); err != nil {
		t.Fatal(err)
	}
	if value.Candidate["sdpMid"] != "0" || value.Candidate["sdpMLineIndex"] != float64(2) || value.Candidate["usernameFragment"] != "ufrag" {
		t.Fatalf("unexpected Core ICE candidate: %#v", value.Candidate)
	}
}
