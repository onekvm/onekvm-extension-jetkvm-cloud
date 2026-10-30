// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/webrtc/v4"
)

const coreWebRTCURL = "ws://unix/api/webrtc/session"

type coreWebRTCClient struct {
	connection *websocket.Conn
	writeMu    sync.Mutex
}

type coreWebRTCSession struct {
	ctx              context.Context
	cancel           context.CancelFunc
	client           *coreWebRTCClient
	hid              *HIDClient
	rpc              rpcHandler
	logger           *slog.Logger
	closeOnce        sync.Once
	initialStateOnce sync.Once
	usbOnce          sync.Once
	hidMu            sync.Mutex
	videoMu          sync.RWMutex
	video            videoState
	rpcOpen          atomic.Bool
	remoteICE        atomic.Uint64
}

type coreOpenMessage struct {
	Type       string   `json:"type"`
	Version    uint8    `json:"version"`
	SDP        string   `json:"sdp"`
	ICEServers []string `json:"ice_servers"`
	PublicIP   string   `json:"public_ip,omitempty"`
	VideoCodec string   `json:"video_codec"`
	Audio      bool     `json:"audio"`
}

type coreCandidateMessage struct {
	Type      string                  `json:"type"`
	Candidate webrtc.ICECandidateInit `json:"candidate"`
}

type coreDataMessage struct {
	Type     string `json:"type"`
	Label    string `json:"label"`
	IsString bool   `json:"is_string"`
	Data     string `json:"data"`
}

type coreServerMessage struct {
	Type     string     `json:"type"`
	Version  uint8      `json:"version"`
	SDP      string     `json:"sdp"`
	Label    string     `json:"label"`
	IsString bool       `json:"is_string"`
	Data     string     `json:"data"`
	State    videoState `json:"state"`
	Error    string     `json:"error"`
}

func newCoreWebRTCSession(options SessionOptions) (*coreWebRTCSession, string, error) {
	offerBytes, err := base64.StdEncoding.DecodeString(options.Offer)
	if err != nil {
		return nil, "", errors.New("decode WebRTC offer")
	}
	var offer webrtc.SessionDescription
	if err := json.Unmarshal(offerBytes, &offer); err != nil || offer.Type != webrtc.SDPTypeOffer {
		return nil, "", errors.New("invalid WebRTC offer")
	}
	media, err := summarizeOfferMedia(&offer)
	if err != nil {
		return nil, "", errors.New("invalid WebRTC offer media")
	}
	if !offerSupports(media, options.VideoCodec) {
		return nil, "", errors.New("remote WebRTC offer does not support the active video codec")
	}
	hid, err := NewHIDClient(options.ExtensionID)
	if err != nil {
		return nil, "", err
	}
	client, err := dialCoreWebRTC(options.Context, hid)
	if err != nil {
		hid.Close()
		return nil, "", err
	}
	publicIP := ""
	if net.ParseIP(options.PublicIP) != nil {
		publicIP = options.PublicIP
	}
	if err := client.write(options.Context, coreOpenMessage{
		Type:       "open",
		Version:    1,
		SDP:        offer.SDP,
		ICEServers: options.ICEServers,
		PublicIP:   publicIP,
		VideoCodec: options.VideoCodec,
		Audio:      false,
	}); err != nil {
		client.close()
		hid.Close()
		return nil, "", errors.New("send Core WebRTC open request")
	}
	answerContext, cancelAnswer := context.WithTimeout(options.Context, 15*time.Second)
	defer cancelAnswer()
	message, err := client.read(answerContext)
	if err != nil {
		client.close()
		hid.Close()
		return nil, "", errors.New("read Core WebRTC answer")
	}
	if message.Type != "answer" || message.Version != 1 || message.SDP == "" {
		client.close()
		hid.Close()
		reason := message.Error
		if reason == "" {
			reason = message.Type
		}
		return nil, "", fmt.Errorf("Core rejected WebRTC request: %s", reason)
	}
	answerBytes, err := json.Marshal(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  message.SDP,
	})
	if err != nil {
		client.close()
		hid.Close()
		return nil, "", errors.New("encode Core WebRTC answer")
	}
	ctx, cancel := context.WithCancel(options.Context)
	session := &coreWebRTCSession{
		ctx: ctx, cancel: cancel, client: client, hid: hid,
		logger: slog.With("session_id", options.SessionID),
		video:  videoState{Ready: false, Streaming: 0, Error: "no_signal"},
	}
	codec := options.VideoCodec
	session.rpc = rpcHandler{
		deviceID: options.DeviceID,
		version:  options.Version,
		hid:      hid,
		video:    session.VideoState,
		usb:      session.USBState,
		codec:    func() string { return codec },
	}
	go session.readLoop()
	return session, base64.StdEncoding.EncodeToString(answerBytes), nil
}

func dialCoreWebRTC(ctx context.Context, hid *HIDClient) (*coreWebRTCClient, error) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+hid.token)
	headers.Set("X-OneKVM-Extension", hid.extensionID)
	dialContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	connection, response, err := websocket.Dial(dialContext, coreWebRTCURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: hid.client.Transport},
		HTTPHeader: headers,
	})
	if err != nil && response != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}
	if err != nil {
		return nil, errors.New("connect to Core WebRTC endpoint")
	}
	connection.SetReadLimit(1 << 20)
	return &coreWebRTCClient{connection: connection}, nil
}

func (c *coreWebRTCClient) write(ctx context.Context, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	writeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.connection.Write(writeContext, websocket.MessageText, payload)
}

func (c *coreWebRTCClient) read(ctx context.Context) (coreServerMessage, error) {
	messageType, payload, err := c.connection.Read(ctx)
	if err != nil {
		return coreServerMessage{}, err
	}
	if messageType != websocket.MessageText {
		return coreServerMessage{}, errors.New("unexpected Core WebRTC message type")
	}
	var message coreServerMessage
	if err := json.Unmarshal(payload, &message); err != nil {
		return coreServerMessage{}, errors.New("invalid Core WebRTC message")
	}
	return message, nil
}

func (c *coreWebRTCClient) close() {
	c.connection.CloseNow()
}

func (s *coreWebRTCSession) AddICECandidate(candidate webrtc.ICECandidateInit) error {
	if candidate.Candidate == "" {
		return nil
	}
	if err := s.client.write(s.ctx, coreCandidateMessage{
		Type:      "ice-candidate",
		Candidate: candidate,
	}); err != nil {
		return errors.New("send remote ICE candidate to Core")
	}
	count := s.remoteICE.Add(1)
	if count == 1 {
		s.logger.Info("applied first remote ICE candidate through Core")
	}
	return nil
}

func (s *coreWebRTCSession) Close() {
	s.closeOnce.Do(func() {
		s.logger.Info("closing Core WebRTC session", "remote_candidate_count", s.remoteICE.Load())
		s.cancel()
		s.client.close()
		s.hid.Close()
	})
}

func (s *coreWebRTCSession) VideoState() videoState {
	s.videoMu.RLock()
	defer s.videoMu.RUnlock()
	return s.video
}

func (s *coreWebRTCSession) USBState() string {
	return readUSBState(defaultUDCClass)
}

func (s *coreWebRTCSession) readLoop() {
	defer s.Close()
	for {
		message, err := s.client.read(s.ctx)
		if err != nil {
			if s.ctx.Err() == nil {
				s.logger.Warn("OneKVM Core WebRTC transport ended")
			}
			return
		}
		switch message.Type {
		case "data-channel-open":
			s.handleDataChannelOpen(message.Label)
		case "data-channel-message":
			payload, err := base64.StdEncoding.DecodeString(message.Data)
			if err == nil {
				s.handleDataChannelMessage(message.Label, payload, message.IsString)
			}
		case "data-channel-close":
			if message.Label == "rpc" {
				s.rpcOpen.Store(false)
			}
		case "video-state":
			s.setVideoState(message.State)
		case "closed", "error":
			return
		}
	}
}

func (s *coreWebRTCSession) handleDataChannelOpen(label string) {
	s.logger.Info("received WebRTC data channel through Core", "label", diagnosticChannelLabel(label))
	if label != "rpc" {
		return
	}
	s.rpcOpen.Store(true)
	s.initialStateOnce.Do(func() {
		s.publishVideoState(s.VideoState())
		usbState := s.USBState()
		s.publishUSBState(usbState)
		s.usbOnce.Do(func() { go s.monitorUSBState(usbState) })
	})
}

func (s *coreWebRTCSession) handleDataChannelMessage(label string, payload []byte, isString bool) {
	switch label {
	case "rpc":
		response := s.rpc.Handle(payload)
		_ = s.sendDataChannel(label, response, true)
	case "hidrpc", "hidrpc-unreliable-ordered", "hidrpc-unreliable-nonordered":
		if isString {
			return
		}
		s.hidMu.Lock()
		response, err := s.hid.HandleMessage(payload)
		s.hidMu.Unlock()
		if err == nil && len(response) != 0 {
			_ = s.sendDataChannel(label, response, false)
		}
	}
}

func (s *coreWebRTCSession) sendDataChannel(label string, payload []byte, isString bool) error {
	return s.client.write(s.ctx, coreDataMessage{
		Type:     "data-channel-message",
		Label:    label,
		IsString: isString,
		Data:     base64.StdEncoding.EncodeToString(payload),
	})
}

func (s *coreWebRTCSession) publishRPCNotification(method string, params any) bool {
	if !s.rpcOpen.Load() {
		return false
	}
	payload, err := marshalRPCNotification(method, params)
	return err == nil && s.sendDataChannel("rpc", payload, true) == nil
}

func (s *coreWebRTCSession) publishVideoState(state videoState) {
	if !s.publishRPCNotification("videoInputState", state) {
		return
	}
	s.logger.Info("published JetKVM video input state through Core",
		"ready", state.Ready,
		"error", state.Error,
		"width", state.Width,
		"height", state.Height,
	)
}

func (s *coreWebRTCSession) publishUSBState(state string) {
	if !s.publishRPCNotification("usbState", state) {
		return
	}
	s.logger.Info("published JetKVM USB state through Core", "state", state)
}

func (s *coreWebRTCSession) monitorUSBState(previous string) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			state := s.USBState()
			if state == previous {
				continue
			}
			previous = state
			s.publishUSBState(state)
		}
	}
}

func (s *coreWebRTCSession) setVideoState(state videoState) {
	s.videoMu.Lock()
	changed := videoStateChanged(s.video, state)
	s.video = state
	s.videoMu.Unlock()
	if changed {
		s.publishVideoState(state)
	}
}
