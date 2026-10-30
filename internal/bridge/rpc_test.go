// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"encoding/json"
	"testing"
)

type fakeHID struct {
	modifier byte
	keys     []byte
	x        uint16
	y        uint16
	wheel    int8
}

func (h *fakeHID) Keyboard(modifier byte, keys []byte) error {
	h.modifier, h.keys = modifier, append([]byte(nil), keys...)
	return nil
}
func (h *fakeHID) Keypress(byte, bool) error               { return nil }
func (h *fakeHID) RelativeMouse(int8, int8, byte) error    { return nil }
func (h *fakeHID) AbsoluteMouse(x, y uint16, _ byte) error { h.x, h.y = x, y; return nil }
func (h *fakeHID) Wheel(wheel int8) error                  { h.wheel = wheel; return nil }
func (h *fakeHID) State() (byte, []byte)                   { return h.modifier, append([]byte(nil), h.keys...) }

func TestRPCKeyboardAndUnknownMethod(t *testing.T) {
	hid := &fakeHID{}
	handler := rpcHandler{deviceID: "onekvm-test", version: "test", hid: hid, video: func() videoState { return videoState{} }}
	response := handler.Handle([]byte(`{"jsonrpc":"2.0","id":7,"method":"keyboardReport","params":{"modifier":2,"keys":[4,5]}}`))
	if hid.modifier != 2 || len(hid.keys) != 2 || hid.keys[1] != 5 {
		t.Fatalf("unexpected HID state %#v", hid)
	}
	var decoded rpcResponse
	if err := json.Unmarshal(response, &decoded); err != nil || decoded.Error != nil || string(decoded.ID) != "7" {
		t.Fatalf("unexpected response %s (%v)", response, err)
	}
	response = handler.Handle([]byte(`{"jsonrpc":"2.0","id":"x","method":"unsupported","params":{}}`))
	if err := json.Unmarshal(response, &decoded); err != nil || decoded.Error == nil || decoded.Error.Code != -32601 {
		t.Fatalf("unexpected method error %s (%v)", response, err)
	}
}

func TestRPCUSBWheelAndCodecQueries(t *testing.T) {
	t.Parallel()
	hid := &fakeHID{}
	handler := rpcHandler{
		deviceID: "onekvm-test",
		version:  "test",
		hid:      hid,
		video:    func() videoState { return videoState{} },
		usb:      func() string { return "configured" },
	}

	for request, want := range map[string]string{
		`{"jsonrpc":"2.0","id":1,"method":"getUSBState","params":{}}`:             `"configured"`,
		`{"jsonrpc":"2.0","id":2,"method":"getSupportedVideoCodecs","params":{}}`: `["h264","h265"]`,
		`{"jsonrpc":"2.0","id":3,"method":"getVideoCodecPreference","params":{}}`: `"h264"`,
	} {
		var response rpcResponse
		if err := json.Unmarshal(handler.Handle([]byte(request)), &response); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(response.Result)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != want {
			t.Fatalf("request %s result = %s, want %s", request, encoded, want)
		}
	}

	response := handler.Handle([]byte(`{"jsonrpc":"2.0","id":4,"method":"wheelReport","params":{"wheelY":-3,"wheelX":0}}`))
	var decoded rpcResponse
	if err := json.Unmarshal(response, &decoded); err != nil || decoded.Error != nil {
		t.Fatalf("unexpected wheel response %s (%v)", response, err)
	}
	if hid.wheel != -3 {
		t.Fatalf("wheel report = %d, want -3", hid.wheel)
	}
}

func TestRPCVideoCodecPreferenceFollowsTheSession(t *testing.T) {
	t.Parallel()
	handler := rpcHandler{
		deviceID: "onekvm-test",
		version:  "test",
		hid:      &fakeHID{},
		video:    func() videoState { return videoState{} },
		codec:    func() string { return "h265" },
	}
	var response rpcResponse
	if err := json.Unmarshal(handler.Handle([]byte(`{"jsonrpc":"2.0","id":3,"method":"getVideoCodecPreference","params":{}}`)), &response); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(response.Result)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `"h265"` {
		t.Fatalf("preference = %s", encoded)
	}
}
