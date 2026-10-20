package bridge

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

type recordedHIDRequest struct {
	path string
	body []byte
}

type recordingHIDTransport struct {
	mu       sync.Mutex
	settings inputSettings
	requests []recordedHIDRequest
}

func (transport *recordingHIDTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet && request.URL.Path == "/api/hid/settings" {
		body, _ := json.Marshal(transport.settings)
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	}
	body, _ := io.ReadAll(request.Body)
	transport.mu.Lock()
	transport.requests = append(transport.requests, recordedHIDRequest{path: request.URL.Path, body: body})
	transport.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(bytes.NewReader(nil)),
		Header:     make(http.Header),
	}, nil
}

func (transport *recordingHIDTransport) snapshot() []recordedHIDRequest {
	transport.mu.Lock()
	defer transport.mu.Unlock()
	return append([]recordedHIDRequest(nil), transport.requests...)
}

func testHIDClient(t *testing.T, settings inputSettings) (*HIDClient, *recordingHIDTransport) {
	t.Helper()
	transport := &recordingHIDTransport{settings: settings}
	hid := newHIDClient("jetkvm-cloud", "token", &http.Client{Transport: transport})
	hid.settings = settings
	hid.lastMouseReport = time.Now()
	t.Cleanup(func() {
		hid.mu.Lock()
		hid.closed = true
		if hid.mouseTimer != nil {
			hid.mouseTimer.Stop()
			hid.mouseTimer = nil
		}
		hid.mu.Unlock()
	})
	return hid, transport
}

func flushTestMouse(hid *HIDClient) {
	hid.mu.Lock()
	if hid.mouseTimer != nil {
		hid.mouseTimer.Stop()
		hid.mouseTimer = nil
	}
	hid.mu.Unlock()
	hid.flushMouse()
}

func decodeRelativeReport(t *testing.T, request recordedHIDRequest) struct {
	Buttons byte `json:"buttons"`
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Wheel   int  `json:"wheel"`
} {
	t.Helper()
	var report struct {
		Buttons byte `json:"buttons"`
		X       int  `json:"x"`
		Y       int  `json:"y"`
		Wheel   int  `json:"wheel"`
	}
	if err := json.Unmarshal(request.body, &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestHIDClientCoalescesRelativeMouseReports(t *testing.T) {
	hid, transport := testHIDClient(t, inputSettings{MouseReportRateHz: 1})
	if err := hid.RelativeMouse(10, -5, 0); err != nil {
		t.Fatal(err)
	}
	if err := hid.RelativeMouse(20, 6, 0); err != nil {
		t.Fatal(err)
	}
	if requests := transport.snapshot(); len(requests) != 0 {
		t.Fatalf("mouse report was sent before paced flush: %+v", requests)
	}
	flushTestMouse(hid)
	requests := transport.snapshot()
	if len(requests) != 1 || requests[0].path != "/api/hid/mouse" {
		t.Fatalf("relative requests = %+v", requests)
	}
	report := decodeRelativeReport(t, requests[0])
	if report.X != 30 || report.Y != 1 || report.Buttons != 0 || report.Wheel != 0 {
		t.Fatalf("coalesced relative report = %+v", report)
	}
}

func TestHIDClientSplitsLargeRelativeMovement(t *testing.T) {
	hid, transport := testHIDClient(t, inputSettings{MouseReportRateHz: 1})
	if err := hid.RelativeMouse(100, -100, 0); err != nil {
		t.Fatal(err)
	}
	if err := hid.RelativeMouse(100, -100, 0); err != nil {
		t.Fatal(err)
	}
	flushTestMouse(hid)
	flushTestMouse(hid)
	requests := transport.snapshot()
	if len(requests) != 2 {
		t.Fatalf("relative request count = %d", len(requests))
	}
	first := decodeRelativeReport(t, requests[0])
	second := decodeRelativeReport(t, requests[1])
	if first.X != 127 || first.Y != -128 || second.X != 73 || second.Y != -72 {
		t.Fatalf("split reports = %+v, %+v", first, second)
	}
}

func TestHIDClientSendsButtonTransitionsImmediately(t *testing.T) {
	hid, transport := testHIDClient(t, inputSettings{MouseReportRateHz: 1})
	if err := hid.RelativeMouse(100, 100, 0); err != nil {
		t.Fatal(err)
	}
	if err := hid.RelativeMouse(100, 100, 0); err != nil {
		t.Fatal(err)
	}
	if err := hid.RelativeMouse(0, 0, 1); err != nil {
		t.Fatal(err)
	}
	requests := transport.snapshot()
	if len(requests) != 1 {
		t.Fatalf("button transition request count = %d", len(requests))
	}
	button := decodeRelativeReport(t, requests[0])
	if button.X != 0 || button.Y != 0 || button.Buttons != 1 {
		t.Fatalf("button transition = %+v", button)
	}
	flushTestMouse(hid)
	flushTestMouse(hid)
	requests = transport.snapshot()
	if len(requests) != 3 {
		t.Fatalf("preserved movement request count = %d", len(requests))
	}
	firstMove := decodeRelativeReport(t, requests[1])
	secondMove := decodeRelativeReport(t, requests[2])
	if firstMove.X != 127 || firstMove.Y != 127 || firstMove.Buttons != 1 ||
		secondMove.X != 73 || secondMove.Y != 73 || secondMove.Buttons != 1 {
		t.Fatalf("preserved movement = %+v, %+v", firstMove, secondMove)
	}
}

func TestHIDClientKeepsLatestAbsolutePosition(t *testing.T) {
	hid, transport := testHIDClient(t, inputSettings{MouseReportRateHz: 1})
	if err := hid.AbsoluteMouse(100, 200, 0); err != nil {
		t.Fatal(err)
	}
	if err := hid.AbsoluteMouse(300, 400, 0); err != nil {
		t.Fatal(err)
	}
	flushTestMouse(hid)
	requests := transport.snapshot()
	if len(requests) != 1 || requests[0].path != "/api/hid/mouse/absolute" {
		t.Fatalf("absolute requests = %+v", requests)
	}
	var report struct {
		X uint16 `json:"x"`
		Y uint16 `json:"y"`
	}
	if err := json.Unmarshal(requests[0].body, &report); err != nil {
		t.Fatal(err)
	}
	if report.X != 300 || report.Y != 400 {
		t.Fatalf("absolute report = %+v", report)
	}
}

func TestHIDClientAppliesScrollInterval(t *testing.T) {
	hid, transport := testHIDClient(t, inputSettings{
		MouseReportRateHz:     60,
		MouseScrollIntervalMS: 150,
	})
	if err := hid.Wheel(1); err != nil {
		t.Fatal(err)
	}
	if err := hid.Wheel(1); err != nil {
		t.Fatal(err)
	}
	if requests := transport.snapshot(); len(requests) != 1 {
		t.Fatalf("wheel request count inside interval = %d", len(requests))
	}
	hid.mu.Lock()
	hid.lastScroll = time.Now().Add(-time.Second)
	hid.mu.Unlock()
	if err := hid.Wheel(-1); err != nil {
		t.Fatal(err)
	}
	requests := transport.snapshot()
	if len(requests) != 2 || decodeRelativeReport(t, requests[1]).Wheel != -1 {
		t.Fatalf("wheel requests = %+v", requests)
	}
}

func TestHIDClientRefreshesDeviceInputSettings(t *testing.T) {
	hid, transport := testHIDClient(t, defaultInputSettings())
	transport.settings = inputSettings{MouseReportRateHz: 125, MouseScrollIntervalMS: 40}
	if err := hid.refreshInputSettings(); err != nil {
		t.Fatal(err)
	}
	hid.mu.Lock()
	settings := hid.settings
	hid.mu.Unlock()
	if settings != transport.settings {
		t.Fatalf("refreshed settings = %+v, want %+v", settings, transport.settings)
	}
}
