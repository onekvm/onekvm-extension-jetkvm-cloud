// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"
)

func TestValidateICEServers(t *testing.T) {
	t.Parallel()
	servers, err := validatedICEServers([]string{"stun:stun.example:3478"})
	if err != nil || len(servers) != 1 || len(servers[0].URLs) != 1 {
		t.Fatalf("unexpected ICE servers %#v, %v", servers, err)
	}
	for _, value := range []string{"https://example", "turn:turn.example"} {
		if _, err := validatedICEServers([]string{value}); err == nil {
			t.Fatalf("unsupported ICE server %q was accepted", value)
		}
	}
}

func TestDiagnosticChannelLabelRedactsUnknownLabels(t *testing.T) {
	t.Parallel()
	if got := diagnosticChannelLabel("rpc"); got != "rpc" {
		t.Fatalf("known label = %q", got)
	}
	const sensitive = "private-channel-name"
	if got := diagnosticChannelLabel(sensitive); got != "other" || strings.Contains(got, sensitive) {
		t.Fatalf("unknown label was not redacted: %q", got)
	}
}

func TestSummarizeOfferMedia(t *testing.T) {
	t.Parallel()
	offer := webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 127.0.0.1",
		"s=-",
		"t=0 0",
		"m=video 9 UDP/TLS/RTP/SAVPF 96",
		"a=mid:0",
		"a=recvonly",
		"a=rtpmap:96 H264/90000",
		"m=audio 9 UDP/TLS/RTP/SAVPF 111",
		"a=mid:1",
		"a=recvonly",
		"a=rtpmap:111 opus/48000/2",
		"m=application 9 UDP/DTLS/SCTP webrtc-datachannel",
		"a=mid:2",
		"a=sctp-port:5000",
		"",
	}, "\r\n")}
	summary, err := summarizeOfferMedia(&offer)
	if err != nil {
		t.Fatal(err)
	}
	if summary.videoSections != 1 || summary.audioSections != 1 || summary.dataSections != 1 || !summary.hasH264 || summary.hasH265 {
		t.Fatalf("unexpected media summary: %#v", summary)
	}
}

func TestDiagnosticWebRTCErrorRedactsMID(t *testing.T) {
	t.Parallel()
	if got := diagnosticWebRTCError(webrtc.ErrSenderWithNoCodecs); got != "sender_no_common_codec" {
		t.Fatalf("sender error code = %q", got)
	}
	const sensitiveMID = "private-mid-value"
	err := fmt.Errorf("%w: %q", errors.New("cannot find transceiver with mid"), sensitiveMID)
	if got := diagnosticWebRTCError(err); got != "remote_mid_unmatched" || strings.Contains(got, sensitiveMID) {
		t.Fatalf("MID error was not safely classified: %q", got)
	}
}

func TestMarshalRPCNotification(t *testing.T) {
	t.Parallel()
	state := videoState{Ready: true, Streaming: 1, Width: 1920, Height: 1080, FPS: 60}
	payload, err := marshalRPCNotification("videoInputState", state)
	if err != nil {
		t.Fatal(err)
	}
	var notification struct {
		JSONRPC string     `json:"jsonrpc"`
		Method  string     `json:"method"`
		Params  videoState `json:"params"`
	}
	if err := json.Unmarshal(payload, &notification); err != nil {
		t.Fatal(err)
	}
	if notification.JSONRPC != "2.0" || notification.Method != "videoInputState" || notification.Params != state {
		t.Fatalf("unexpected notification: %#v", notification)
	}

	payload, err = marshalRPCNotification("usbState", "configured")
	if err != nil {
		t.Fatal(err)
	}
	var usbNotification struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  string `json:"params"`
	}
	if err := json.Unmarshal(payload, &usbNotification); err != nil {
		t.Fatal(err)
	}
	if usbNotification.JSONRPC != "2.0" || usbNotification.Method != "usbState" || usbNotification.Params != "configured" {
		t.Fatalf("unexpected USB notification: %#v", usbNotification)
	}
}

func TestVideoStateChanged(t *testing.T) {
	t.Parallel()
	ready := videoState{Ready: true, Streaming: 1, Width: 1920, Height: 1080, FPS: 60}
	if videoStateChanged(ready, videoState{Ready: true, Streaming: 1, Width: 1920, Height: 1080, FPS: 60.4}) {
		t.Fatal("minor frame-rate jitter should not publish a state event")
	}
	if !videoStateChanged(ready, videoState{Ready: false, Error: "no_signal", Width: 1920, Height: 1080, FPS: 60}) {
		t.Fatal("signal loss must publish a state event")
	}
}
