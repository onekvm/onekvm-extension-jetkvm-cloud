// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestDeviceForwardsH265(t *testing.T) {
	if os.Getenv("ONEKVM_DEVICE_PROBE") == "" {
		t.Skip("set ONEKVM_DEVICE_PROBE=1 on a device to check the live encoder")
	}
	codec, err := probeVideoCodec("cloud-jetkvm")
	if err != nil {
		t.Fatal(err)
	}
	if codec != "h265" {
		t.Fatalf("media info codec = %s", codec)
	}

	stream, err := openMedia("cloud-jetkvm", "h265")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	frameCh := make(chan mediaFrame, 1)
	errCh := make(chan error, 1)
	go func() {
		frame, readErr := stream.ReadFrame()
		if readErr != nil {
			errCh <- readErr
			return
		}
		frameCh <- frame
	}()
	select {
	case frame := <-frameCh:
		defer frame.Release()
		if frame.Codec != 2 || len(frame.Payload) == 0 {
			t.Fatalf("shared frame codec=%d bytes=%d", frame.Codec, len(frame.Payload))
		}
	case err := <-errCh:
		t.Fatal(err)
	case <-time.After(8 * time.Second):
		_ = stream.Interrupt()
		t.Fatal("timed out waiting for an H.265 frame")
	}

	offerPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer offerPC.Close()
	if _, err := offerPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatal(err)
	}
	offer, err := offerPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(offer)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	session, answer, err := newCoreWebRTCSession(SessionOptions{
		Context:     ctx,
		ExtensionID: "cloud-jetkvm",
		DeviceID:    "probe",
		Version:     "probe",
		SessionID:   1,
		Offer:       base64.StdEncoding.EncodeToString(encoded),
		ICEServers:  []string{},
		VideoCodec:  "h265",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	raw, err := base64.StdEncoding.DecodeString(answer)
	if err != nil {
		t.Fatal(err)
	}
	var decoded webrtc.SessionDescription
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(decoded.SDP, "H265/90000") {
		t.Fatalf("Core answer did not select H.265:\n%s", decoded.SDP)
	}
}
