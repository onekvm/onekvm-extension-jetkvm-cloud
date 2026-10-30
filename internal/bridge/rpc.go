// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"encoding/json"
	"errors"
	"os"
)

type hidController interface {
	Keyboard(byte, []byte) error
	Keypress(byte, bool) error
	RelativeMouse(int8, int8, byte) error
	AbsoluteMouse(uint16, uint16, byte) error
	Wheel(int8) error
	State() (byte, []byte)
}

type videoState struct {
	Ready     bool    `json:"ready"`
	Streaming uint8   `json:"streaming"`
	Error     string  `json:"error,omitempty"`
	Width     uint16  `json:"width"`
	Height    uint16  `json:"height"`
	FPS       float64 `json:"fps"`
}

type rpcHandler struct {
	deviceID string
	version  string
	hid      hidController
	video    func() videoState
	usb      func() string
	codec    func() string
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ID      json.RawMessage `json:"id"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
	ID      json.RawMessage `json:"id"`
}

func (h *rpcHandler) Handle(data []byte) []byte {
	var request rpcRequest
	if err := json.Unmarshal(data, &request); err != nil || request.JSONRPC != "2.0" || request.Method == "" {
		return marshalRPC(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "Parse error"}, ID: json.RawMessage("null")})
	}
	result, rpcErr := h.call(request.Method, request.Params)
	return marshalRPC(rpcResponse{JSONRPC: "2.0", Result: result, Error: rpcErr, ID: normalizedID(request.ID)})
}

func (h *rpcHandler) call(method string, raw json.RawMessage) (any, *rpcError) {
	internal := func(err error) (any, *rpcError) {
		return nil, &rpcError{Code: -32603, Message: "Internal error", Data: err.Error()}
	}
	switch method {
	case "ping":
		return "pong", nil
	case "getDeviceID":
		return h.deviceID, nil
	case "getDeviceCapabilities":
		return []string{}, nil
	case "getVideoState":
		return h.video(), nil
	case "getUSBState":
		if h.usb == nil {
			return "not attached", nil
		}
		return h.usb(), nil
	case "getSupportedVideoCodecs":
		return []string{"h264", "h265"}, nil
	case "getVideoCodecPreference":
		if h.codec != nil {
			if codec := h.codec(); codec == "h264" || codec == "h265" {
				return codec, nil
			}
		}
		return "h264", nil
	case "getNetworkSettings":
		hostname, _ := os.Hostname()
		return map[string]string{"hostname": hostname}, nil
	case "getKeyboardLedState":
		return map[string]bool{"num_lock": false, "caps_lock": false, "scroll_lock": false, "compose": false, "kana": false, "shift": false}, nil
	case "getKeyDownState":
		modifier, keys := h.hid.State()
		return struct {
			Modifier byte   `json:"modifier"`
			Keys     []byte `json:"keys"`
		}{modifier, keys}, nil
	case "getLocalVersion":
		return map[string]string{"appVersion": h.version, "systemVersion": "OneKVM"}, nil
	case "keyboardReport":
		var params struct {
			Modifier int   `json:"modifier"`
			Keys     []int `json:"keys"`
		}
		if err := decodeParams(raw, &params); err != nil || !byteRange(params.Modifier) || len(params.Keys) > 6 {
			return invalidParams()
		}
		keys := make([]byte, len(params.Keys))
		for index, key := range params.Keys {
			if !byteRange(key) {
				return invalidParams()
			}
			keys[index] = byte(key)
		}
		if err := h.hid.Keyboard(byte(params.Modifier), keys); err != nil {
			return internal(err)
		}
		return nil, nil
	case "keypressReport":
		var params struct {
			Key     int   `json:"key"`
			Press   *bool `json:"press"`
			Pressed *bool `json:"pressed"`
		}
		if err := decodeParams(raw, &params); err != nil || !byteRange(params.Key) || params.Press == nil && params.Pressed == nil {
			return invalidParams()
		}
		pressed := params.Pressed
		if params.Press != nil {
			pressed = params.Press
		}
		if err := h.hid.Keypress(byte(params.Key), *pressed); err != nil {
			return internal(err)
		}
		return nil, nil
	case "absMouseReport":
		var params struct {
			X       int `json:"x"`
			Y       int `json:"y"`
			Buttons int `json:"buttons"`
		}
		if err := decodeParams(raw, &params); err != nil || params.X < 0 || params.X > 32767 || params.Y < 0 || params.Y > 32767 || !byteRange(params.Buttons) {
			return invalidParams()
		}
		if err := h.hid.AbsoluteMouse(uint16(params.X), uint16(params.Y), byte(params.Buttons)); err != nil {
			return internal(err)
		}
		return nil, nil
	case "relMouseReport":
		var params struct {
			DX      int `json:"dx"`
			DY      int `json:"dy"`
			Buttons int `json:"buttons"`
		}
		if err := decodeParams(raw, &params); err != nil || params.DX < -128 || params.DX > 127 || params.DY < -128 || params.DY > 127 || !byteRange(params.Buttons) {
			return invalidParams()
		}
		if err := h.hid.RelativeMouse(int8(params.DX), int8(params.DY), byte(params.Buttons)); err != nil {
			return internal(err)
		}
		return nil, nil
	case "wheelReport":
		var params struct {
			WheelY int `json:"wheelY"`
			WheelX int `json:"wheelX"`
		}
		if err := decodeParams(raw, &params); err != nil || params.WheelY < -128 || params.WheelY > 127 || params.WheelX < -128 || params.WheelX > 127 {
			return invalidParams()
		}
		if err := h.hid.Wheel(int8(params.WheelY)); err != nil {
			return internal(err)
		}
		return nil, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "Method not found"}
	}
}

func decodeParams(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return errors.New("params are missing")
	}
	return json.Unmarshal(raw, target)
}

func invalidParams() (any, *rpcError) {
	return nil, &rpcError{Code: -32602, Message: "Invalid params"}
}

func byteRange(value int) bool {
	return value >= 0 && value <= 255
}

func normalizedID(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func marshalRPC(response rpcResponse) []byte {
	data, err := json.Marshal(response)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","error":{"code":-32603,"message":"Internal error"},"id":null}`)
	}
	return data
}
