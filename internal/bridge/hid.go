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
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	defaultControlSocket         = "/run/onekvm/extension-control.sock"
	defaultMouseReportRateHz     = 60
	maximumMouseReportRateHz     = 1000
	maximumMouseScrollIntervalMS = 150
	inputSettingsRefreshInterval = time.Second
)

type inputSettings struct {
	MouseReportRateHz     int `json:"mouse_report_rate_hz"`
	MouseScrollIntervalMS int `json:"mouse_scroll_interval_ms"`
}

func defaultInputSettings() inputSettings {
	return inputSettings{MouseReportRateHz: defaultMouseReportRateHz}
}

func (settings inputSettings) valid() bool {
	return settings.MouseReportRateHz >= 1 &&
		settings.MouseReportRateHz <= maximumMouseReportRateHz &&
		settings.MouseScrollIntervalMS >= 0 &&
		settings.MouseScrollIntervalMS <= maximumMouseScrollIntervalMS
}

type pendingMouseKind uint8

const (
	pendingMouseNone pendingMouseKind = iota
	pendingMouseRelative
	pendingMouseAbsolute
)

type mouseReport struct {
	absolute bool
	buttons  byte
	x        int8
	y        int8
	absX     uint16
	absY     uint16
}

type HIDClient struct {
	extensionID string
	token       string
	client      *http.Client
	postMu      sync.Mutex
	mu          sync.Mutex
	modifier    byte
	keys        []byte

	settings        inputSettings
	mouseButtons    byte
	mouseAbsolute   bool
	lastMouseReport time.Time
	lastScroll      time.Time
	pendingKind     pendingMouseKind
	pendingButtons  byte
	pendingDX       int
	pendingDY       int
	pendingAbsX     uint16
	pendingAbsY     uint16
	mouseTimer      *time.Timer
	closed          bool

	done      chan struct{}
	closeOnce sync.Once
	pollWG    sync.WaitGroup
}

func NewHIDClient(extensionID string) (*HIDClient, error) {
	token, err := readExtensionToken()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", defaultControlSocket)
	}}
	h := newHIDClient(extensionID, token, &http.Client{Transport: transport, Timeout: 3 * time.Second})
	if err := h.refreshInputSettings(); err != nil {
		slog.Warn("could not read OneKVM input settings; using defaults", "error", diagnosticError(err))
	}
	h.pollWG.Add(1)
	go h.pollInputSettings()
	return h, nil
}

func newHIDClient(extensionID, token string, client *http.Client) *HIDClient {
	return &HIDClient{
		extensionID: extensionID,
		token:       token,
		client:      client,
		settings:    defaultInputSettings(),
		done:        make(chan struct{}),
	}
}

func (h *HIDClient) Close() {
	h.closeOnce.Do(func() {
		close(h.done)
		h.pollWG.Wait()

		h.postMu.Lock()
		h.mu.Lock()
		h.closed = true
		if h.mouseTimer != nil {
			h.mouseTimer.Stop()
			h.mouseTimer = nil
		}
		buttons := h.mouseButtons
		mouseAbsolute := h.mouseAbsolute
		absX, absY := h.pendingAbsX, h.pendingAbsY
		h.pendingKind = pendingMouseNone
		h.pendingDX = 0
		h.pendingDY = 0
		h.mu.Unlock()

		_ = h.post("/api/hid/keyboard", struct {
			Modifiers byte   `json:"modifiers"`
			Keys      []byte `json:"keys"`
		}{0, nil})
		if buttons != 0 {
			if mouseAbsolute {
				_ = h.postAbsoluteMouse(0, absX, absY)
			} else {
				_ = h.postRelativeMouse(0, 0, 0, 0)
			}
		}
		h.postMu.Unlock()

		if transport, ok := h.client.Transport.(*http.Transport); ok {
			transport.CloseIdleConnections()
		}
	})
}

func (h *HIDClient) Keyboard(modifier byte, keys []byte) error {
	if len(keys) > 6 {
		return errors.New("keyboard report contains more than six keys")
	}
	copyKeys := append([]byte(nil), keys...)
	h.postMu.Lock()
	defer h.postMu.Unlock()
	if h.isClosed() {
		return errors.New("HID client is closed")
	}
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
	h.postMu.Lock()
	defer h.postMu.Unlock()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("HID client is closed")
	}
	buttonChanged := buttons != h.mouseButtons
	modeChanged := h.pendingKind != pendingMouseNone && h.pendingKind != pendingMouseRelative
	if buttonChanged && !modeChanged {
		if h.mouseTimer != nil {
			h.mouseTimer.Stop()
			h.mouseTimer = nil
		}
		if h.pendingKind == pendingMouseRelative {
			h.pendingButtons = buttons
		}
		h.mouseButtons = buttons
		h.mouseAbsolute = false
		h.lastMouseReport = time.Now()
		h.scheduleMouseLocked()
		h.mu.Unlock()
		return h.postRelativeMouse(buttons, dx, dy, 0)
	}
	if modeChanged {
		_ = h.takeAllPendingLocked()
		h.mouseButtons = buttons
		h.mouseAbsolute = false
		h.lastMouseReport = time.Now()
		h.mu.Unlock()
		return h.postRelativeMouse(buttons, dx, dy, 0)
	}
	h.mouseButtons = buttons
	h.mouseAbsolute = false
	if dx == 0 && dy == 0 {
		h.mu.Unlock()
		return nil
	}
	h.pendingKind = pendingMouseRelative
	h.pendingButtons = buttons
	h.pendingDX += int(dx)
	h.pendingDY += int(dy)
	h.scheduleMouseLocked()
	h.mu.Unlock()
	return nil
}

func (h *HIDClient) AbsoluteMouse(x, y uint16, buttons byte) error {
	if x > 32767 || y > 32767 {
		return errors.New("absolute mouse coordinates are out of range")
	}
	h.postMu.Lock()
	defer h.postMu.Unlock()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("HID client is closed")
	}
	buttonChanged := buttons != h.mouseButtons
	modeChanged := h.pendingKind != pendingMouseNone && h.pendingKind != pendingMouseAbsolute
	if buttonChanged || modeChanged {
		_ = h.takeAllPendingLocked()
		h.mouseButtons = buttons
		h.mouseAbsolute = true
		h.lastMouseReport = time.Now()
		h.mu.Unlock()
		return h.postAbsoluteMouse(buttons, x, y)
	}
	h.mouseButtons = buttons
	h.mouseAbsolute = true
	h.pendingKind = pendingMouseAbsolute
	h.pendingButtons = buttons
	h.pendingAbsX = x
	h.pendingAbsY = y
	h.scheduleMouseLocked()
	h.mu.Unlock()
	return nil
}

func (h *HIDClient) Wheel(wheel int8) error {
	if wheel == 0 {
		return nil
	}
	h.postMu.Lock()
	defer h.postMu.Unlock()
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return errors.New("HID client is closed")
	}
	now := time.Now()
	interval := time.Duration(h.settings.MouseScrollIntervalMS) * time.Millisecond
	if interval > 0 && !h.lastScroll.IsZero() && now.Sub(h.lastScroll) < interval {
		h.mu.Unlock()
		return nil
	}
	h.lastScroll = now
	buttons := h.mouseButtons
	h.mu.Unlock()
	return h.postRelativeMouse(buttons, 0, 0, wheel)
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

func (h *HIDClient) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

func (h *HIDClient) scheduleMouseLocked() {
	if h.mouseTimer != nil || h.pendingKind == pendingMouseNone || h.closed {
		return
	}
	interval := time.Second / time.Duration(h.settings.MouseReportRateHz)
	delay := time.Duration(0)
	if !h.lastMouseReport.IsZero() {
		delay = interval - time.Since(h.lastMouseReport)
		if delay < 0 {
			delay = 0
		}
	}
	h.mouseTimer = time.AfterFunc(delay, h.flushMouse)
}

func (h *HIDClient) flushMouse() {
	h.postMu.Lock()
	h.mu.Lock()
	h.mouseTimer = nil
	if h.closed {
		h.mu.Unlock()
		h.postMu.Unlock()
		return
	}
	report, ok := h.takeNextPendingLocked()
	if ok {
		h.lastMouseReport = time.Now()
	}
	h.scheduleMouseLocked()
	h.mu.Unlock()
	var err error
	if ok {
		err = h.postMouseReport(report)
	}
	h.postMu.Unlock()
	if err != nil {
		slog.Warn("could not send paced OneKVM mouse report", "error", diagnosticError(err))
	}
}

func (h *HIDClient) takeNextPendingLocked() (mouseReport, bool) {
	switch h.pendingKind {
	case pendingMouseRelative:
		x := clampInt8(h.pendingDX)
		y := clampInt8(h.pendingDY)
		h.pendingDX -= int(x)
		h.pendingDY -= int(y)
		report := mouseReport{buttons: h.pendingButtons, x: x, y: y}
		if h.pendingDX == 0 && h.pendingDY == 0 {
			h.pendingKind = pendingMouseNone
		}
		return report, true
	case pendingMouseAbsolute:
		report := mouseReport{
			absolute: true,
			buttons:  h.pendingButtons,
			absX:     h.pendingAbsX,
			absY:     h.pendingAbsY,
		}
		h.pendingKind = pendingMouseNone
		return report, true
	default:
		return mouseReport{}, false
	}
}

func (h *HIDClient) takeAllPendingLocked() []mouseReport {
	if h.mouseTimer != nil {
		h.mouseTimer.Stop()
		h.mouseTimer = nil
	}
	var reports []mouseReport
	for {
		report, ok := h.takeNextPendingLocked()
		if !ok {
			return reports
		}
		reports = append(reports, report)
	}
}

func clampInt8(value int) int8 {
	if value > 127 {
		return 127
	}
	if value < -128 {
		return -128
	}
	return int8(value)
}

func (h *HIDClient) postMouseReport(report mouseReport) error {
	if report.absolute {
		return h.postAbsoluteMouse(report.buttons, report.absX, report.absY)
	}
	return h.postRelativeMouse(report.buttons, report.x, report.y, 0)
}

func (h *HIDClient) postRelativeMouse(buttons byte, x, y, wheel int8) error {
	return h.post("/api/hid/mouse", struct {
		Buttons byte `json:"buttons"`
		X       int8 `json:"x"`
		Y       int8 `json:"y"`
		Wheel   int8 `json:"wheel"`
	}{buttons, x, y, wheel})
}

func (h *HIDClient) postAbsoluteMouse(buttons byte, x, y uint16) error {
	return h.post("/api/hid/mouse/absolute", struct {
		Buttons uint16 `json:"buttons"`
		X       uint16 `json:"x"`
		Y       uint16 `json:"y"`
	}{uint16(buttons), x, y})
}

func (h *HIDClient) refreshInputSettings() error {
	var settings inputSettings
	if err := h.get("/api/hid/settings", &settings); err != nil {
		return err
	}
	if !settings.valid() {
		return errors.New("OneKVM returned invalid input settings")
	}
	h.mu.Lock()
	rateChanged := settings.MouseReportRateHz != h.settings.MouseReportRateHz
	h.settings = settings
	if rateChanged && h.mouseTimer != nil {
		h.mouseTimer.Stop()
		h.mouseTimer = nil
		h.scheduleMouseLocked()
	}
	h.mu.Unlock()
	return nil
}

func (h *HIDClient) pollInputSettings() {
	defer h.pollWG.Done()
	ticker := time.NewTicker(inputSettingsRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-ticker.C:
			_ = h.refreshInputSettings()
		}
	}
}

func (h *HIDClient) get(path string, target any) error {
	request, err := http.NewRequest(http.MethodGet, "http://unix"+path, nil)
	if err != nil {
		return err
	}
	h.setHeaders(request)
	response, err := h.client.Do(request)
	if err != nil {
		return fmt.Errorf("read OneKVM HID settings: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("OneKVM HID settings endpoint returned %s: %s", response.Status, bytes.TrimSpace(message))
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(target); err != nil {
		return fmt.Errorf("decode OneKVM HID settings: %w", err)
	}
	return nil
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
	h.setHeaders(request)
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

func (h *HIDClient) setHeaders(request *http.Request) {
	request.Header.Set("Authorization", "Bearer "+h.token)
	request.Header.Set("X-OneKVM-Extension", h.extensionID)
}
