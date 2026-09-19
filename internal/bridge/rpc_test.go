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
}

func (h *fakeHID) Keyboard(modifier byte, keys []byte) error {
	h.modifier, h.keys = modifier, append([]byte(nil), keys...)
	return nil
}
func (h *fakeHID) Keypress(byte, bool) error               { return nil }
func (h *fakeHID) RelativeMouse(int8, int8, byte) error    { return nil }
func (h *fakeHID) AbsoluteMouse(x, y uint16, _ byte) error { h.x, h.y = x, y; return nil }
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
