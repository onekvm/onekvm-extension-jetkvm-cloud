// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const defaultControlSocket = "/run/onekvm/extension-control.sock"

type HIDClient struct {
	extensionID string
	token       string
	client      *http.Client
	mu          sync.Mutex
	modifier    byte
	keys        []byte
}

func NewHIDClient(extensionID string) (*HIDClient, error) {
	token, err := readExtensionToken()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", defaultControlSocket)
	}}
	return &HIDClient{
		extensionID: extensionID,
		token:       token,
		client:      &http.Client{Transport: transport, Timeout: 3 * time.Second},
	}, nil
}

func (h *HIDClient) Close() {
	_ = h.Keyboard(0, nil)
	if transport, ok := h.client.Transport.(*http.Transport); ok {
		transport.CloseIdleConnections()
	}
}

func (h *HIDClient) Keyboard(modifier byte, keys []byte) error {
	if len(keys) > 6 {
		return errors.New("keyboard report contains more than six keys")
	}
	copyKeys := append([]byte(nil), keys...)
	if err := h.post("/api/hid/keyboard", struct {
		Modifiers byte   `json:"modifiers"`
		Keys      []byte `json:"keys"`
	}{modifier, copyKeys}); err != nil {
		return err
	}
	h.mu.Lock()
	h.modifier = modifier
	h.keys = copyKeys
	h.mu.Unlock()
	return nil
}

func (h *HIDClient) Keypress(key byte, pressed bool) error {
	h.mu.Lock()
	modifier := h.modifier
	keys := append([]byte(nil), h.keys...)
	h.mu.Unlock()
	index := -1
	for position, current := range keys {
		if current == key {
			index = position
			break
		}
	}
	if pressed && index < 0 {
		if len(keys) >= 6 {
			return errors.New("keyboard report is full")
		}
		keys = append(keys, key)
	} else if !pressed && index >= 0 {
		keys = append(keys[:index], keys[index+1:]...)
	}
	return h.Keyboard(modifier, keys)
}

func (h *HIDClient) RelativeMouse(dx, dy int8, buttons byte) error {
	return h.post("/api/hid/mouse", struct {
		Buttons byte `json:"buttons"`
		X       int8 `json:"x"`
		Y       int8 `json:"y"`
		Wheel   int8 `json:"wheel"`
	}{buttons, dx, dy, 0})
}

func (h *HIDClient) AbsoluteMouse(x, y uint16, buttons byte) error {
	if x > 32767 || y > 32767 {
		return errors.New("absolute mouse coordinates are out of range")
	}
	return h.post("/api/hid/mouse/absolute", struct {
		Buttons uint16 `json:"buttons"`
		X       uint16 `json:"x"`
		Y       uint16 `json:"y"`
	}{uint16(buttons), x, y})
}

func (h *HIDClient) State() (byte, []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.modifier, append([]byte(nil), h.keys...)
}

func (h *HIDClient) HandleMessage(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty HID RPC message")
	}
	switch data[0] {
	case 0x01:
		if len(data) != 2 || data[1] != 0x01 {
			return nil, errors.New("unsupported HID RPC handshake")
		}
		return []byte{0x01, 0x01}, nil
	case 0x02:
		if len(data) < 2 || len(data) > 8 {
			return nil, errors.New("invalid keyboard HID RPC report")
		}
		return nil, h.Keyboard(data[1], data[2:])
	case 0x03:
		if len(data) != 10 {
			return nil, errors.New("invalid absolute mouse HID RPC report")
		}
		x := binary.BigEndian.Uint32(data[1:5])
		y := binary.BigEndian.Uint32(data[5:9])
		if x > 32767 || y > 32767 {
			return nil, errors.New("absolute mouse coordinates are out of range")
		}
		return nil, h.AbsoluteMouse(uint16(x), uint16(y), data[9])
	case 0x05:
		if len(data) != 3 || data[2] > 1 {
			return nil, errors.New("invalid keypress HID RPC report")
		}
		return nil, h.Keypress(data[1], data[2] == 1)
	case 0x06:
		if len(data) != 4 {
			return nil, errors.New("invalid relative mouse HID RPC report")
		}
		return nil, h.RelativeMouse(int8(data[1]), int8(data[2]), data[3])
	case 0x09:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported HID RPC message type 0x%02x", data[0])
	}
}

func (h *HIDClient) post(path string, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	request, err := http.NewRequest(http.MethodPost, "http://unix"+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+h.token)
	request.Header.Set("X-OneKVM-Extension", h.extensionID)
	response, err := h.client.Do(request)
	if err != nil {
		return fmt.Errorf("send OneKVM HID report: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		_, _ = io.Copy(io.Discard, response.Body)
		return nil
	}
	message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	return fmt.Errorf("OneKVM HID endpoint returned %s: %s", response.Status, bytes.TrimSpace(message))
}
