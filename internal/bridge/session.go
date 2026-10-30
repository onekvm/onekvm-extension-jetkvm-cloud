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
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type SessionOptions struct {
	Context     context.Context
	ExtensionID string
	DeviceID    string
	Version     string
	SessionID   uint64
	Offer       string
	ICEServers  []string
	PublicIP    string
	VideoCodec  string
	Signal      func(string, any) error
}

type CloudSession interface {
	AddICECandidate(webrtc.ICECandidateInit) error
	Close()
}

type Session struct {
	ctx        context.Context
	cancel     context.CancelFunc
	pc         *webrtc.PeerConnection
	track      *webrtc.TrackLocalStaticSample
	hid        *HIDClient
	rpc        rpcHandler
	closeOnce  sync.Once
	mediaOnce  sync.Once
	usbOnce    sync.Once
	rpcMu      sync.Mutex
	rpcChannel *webrtc.DataChannel
	hidMu      sync.Mutex
	videoMu    sync.RWMutex
	video      videoState
	videoCodec string
	logger     *slog.Logger
	localICE   atomic.Uint64
	remoteICE  atomic.Uint64
}

func NewSession(options SessionOptions) (CloudSession, string, error) {
	codec, err := sessionVideoCodec(options)
	if err != nil {
		return nil, "", err
	}
	options.VideoCodec = codec
	slog.With("session_id", options.SessionID).Info("selected JetKVM video codec", "codec", codec)
	session, answer, err := newCoreWebRTCSession(options)
	if err == nil {
		slog.With("session_id", options.SessionID).Info("connected to OneKVM Core WebRTC transport")
		return session, answer, nil
	}
	slog.With("session_id", options.SessionID).Warn(
		"OneKVM Core WebRTC transport is unavailable; using compatibility transport",
		"error", diagnosticError(err),
	)
	return newPionSession(options)
}

func newPionSession(options SessionOptions) (*Session, string, error) {
	logger := slog.With("session_id", options.SessionID)
	logger.Info("creating WebRTC peer connection",
		"has_public_ip", net.ParseIP(options.PublicIP) != nil,
		"ice_server_count", len(options.ICEServers),
		"offer_bytes", len(options.Offer),
	)
	if options.Signal == nil {
		return nil, "", errors.New("signaling callback is required")
	}
	logger.Info("decoding WebRTC offer")
	offerBytes, err := base64.StdEncoding.DecodeString(options.Offer)
	if err != nil {
		return nil, "", errors.New("decode WebRTC offer")
	}
	logger.Info("decoded WebRTC offer", "decoded_bytes", len(offerBytes))
	var offer webrtc.SessionDescription
	if err := json.Unmarshal(offerBytes, &offer); err != nil || offer.Type != webrtc.SDPTypeOffer {
		return nil, "", errors.New("invalid WebRTC offer")
	}
	offerMedia, err := summarizeOfferMedia(&offer)
	if err != nil {
		return nil, "", errors.New("invalid WebRTC offer media")
	}
	logger.Info("parsed WebRTC offer",
		"video_sections", offerMedia.videoSections,
		"audio_sections", offerMedia.audioSections,
		"data_sections", offerMedia.dataSections,
		"video_has_h264", offerMedia.hasH264,
		"video_has_h265", offerMedia.hasH265,
	)
	hid, err := NewHIDClient(options.ExtensionID)
	if err != nil {
		return nil, "", err
	}
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		hid.Close()
		return nil, "", err
	}
	interceptors := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(mediaEngine, interceptors); err != nil {
		hid.Close()
		return nil, "", err
	}
	settings := webrtc.SettingEngine{}
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	if net.ParseIP(options.PublicIP) != nil {
		if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			CIDR: "0.0.0.0/0", External: []string{options.PublicIP}, Mode: webrtc.ICEAddressRewriteAppend, AsCandidateType: webrtc.ICECandidateTypeSrflx,
		}); err != nil {
			logger.Warn("could not configure cloud IP candidate", "error_type", fmt.Sprintf("%T", err))
			hid.Close()
			return nil, "", errors.New("configure cloud IP candidate")
		}
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(mediaEngine), webrtc.WithInterceptorRegistry(interceptors), webrtc.WithSettingEngine(settings))
	iceServers, err := validatedICEServers(options.ICEServers)
	if err != nil {
		hid.Close()
		return nil, "", err
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		logger.Warn("could not create WebRTC peer connection", "error_type", fmt.Sprintf("%T", err))
		hid.Close()
		return nil, "", errors.New("create WebRTC peer connection")
	}
	mime, err := videoTrackMIME(options.VideoCodec)
	if err != nil || !offerSupports(offerMedia, options.VideoCodec) {
		pc.Close()
		hid.Close()
		return nil, "", errors.New("remote WebRTC offer does not support the active video codec")
	}
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: mime}, "video", "kvm")
	if err != nil {
		pc.Close()
		hid.Close()
		return nil, "", err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		pc.Close()
		hid.Close()
		return nil, "", err
	}
	ctx, cancel := context.WithCancel(options.Context)
	codec := options.VideoCodec
	session := &Session{
		ctx: ctx, cancel: cancel, pc: pc, track: track, hid: hid,
		video:      videoState{Ready: false, Streaming: 0, Error: "no_signal"},
		videoCodec: codec,
		logger:     logger,
	}
	session.rpc = rpcHandler{
		deviceID: options.DeviceID,
		version:  options.Version,
		hid:      hid,
		video:    session.VideoState,
		usb:      session.USBState,
		codec:    func() string { return codec },
	}
	if sender != nil {
		go drainRTCP(ctx, sender)
	}
	pc.OnDataChannel(session.onDataChannel)
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate == nil {
			logger.Info("local ICE candidate gathering completed", "candidate_count", session.localICE.Load())
			return
		}
		count := session.localICE.Add(1)
		if count == 1 {
			logger.Info("generated first local ICE candidate")
		}
		if err := options.Signal("new-ice-candidate", candidate.ToJSON()); err != nil {
			logger.Warn("could not send local ICE candidate", "candidate_number", count, "error", diagnosticError(err))
		}
	})
	pc.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) {
		logger.Info("ICE gathering state changed", "state", state.String())
	})
	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		logger.Info("ICE connection state changed", "state", state.String())
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		logger.Info("WebRTC peer connection state changed", "state", state.String())
		switch state {
		case webrtc.PeerConnectionStateConnected:
			if session.track != nil {
				session.mediaOnce.Do(func() { go session.runMedia(options.ExtensionID) })
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			session.Close()
		}
	})
	if err := pc.SetRemoteDescription(offer); err != nil {
		logger.Warn("could not apply remote WebRTC description", "error_code", diagnosticWebRTCError(err), "error_type", fmt.Sprintf("%T", err))
		session.Close()
		return nil, "", errors.New("apply WebRTC offer")
	}
	transceiverSummary := summarizeTransceivers(pc.GetTransceivers())
	logger.Info("applied remote WebRTC description",
		"transceiver_count", transceiverSummary.count,
		"transceiver_with_mid_count", transceiverSummary.withMID,
		"transceiver_with_sender_count", transceiverSummary.withSender,
	)
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		logger.Warn("could not create local WebRTC answer", "error_code", diagnosticWebRTCError(err), "error_type", fmt.Sprintf("%T", err))
		session.Close()
		return nil, "", errors.New("create WebRTC answer")
	}
	logger.Info("created local WebRTC answer")
	if err := pc.SetLocalDescription(answer); err != nil {
		logger.Warn("could not apply local WebRTC description", "error_type", fmt.Sprintf("%T", err))
		session.Close()
		return nil, "", errors.New("apply local WebRTC answer")
	}
	logger.Info("applied local WebRTC description")
	answerBytes, err := json.Marshal(pc.LocalDescription())
	if err != nil {
		session.Close()
		return nil, "", fmt.Errorf("encode WebRTC answer: %w", err)
	}
	return session, base64.StdEncoding.EncodeToString(answerBytes), nil
}

func (s *Session) AddICECandidate(candidate webrtc.ICECandidateInit) error {
	if strings.TrimSpace(candidate.Candidate) == "" {
		return nil
	}
	if err := s.pc.AddICECandidate(candidate); err != nil {
		s.logger.Warn("could not apply remote ICE candidate", "error_type", fmt.Sprintf("%T", err))
		return errors.New("apply remote ICE candidate")
	}
	count := s.remoteICE.Add(1)
	if count == 1 {
		s.logger.Info("applied first remote ICE candidate")
	}
	return nil
}

func (s *Session) Close() {
	s.closeOnce.Do(func() {
		s.logger.Info("closing WebRTC session", "local_candidate_count", s.localICE.Load(), "remote_candidate_count", s.remoteICE.Load())
		s.cancel()
		_ = s.pc.Close()
		s.hid.Close()
	})
}

func (s *Session) VideoState() videoState {
	s.videoMu.RLock()
	defer s.videoMu.RUnlock()
	return s.video
}

func (s *Session) onDataChannel(channel *webrtc.DataChannel) {
	s.logger.Info("received WebRTC data channel", "label", diagnosticChannelLabel(channel.Label()))
	switch channel.Label() {
	case "rpc":
		s.rpcMu.Lock()
		s.rpcChannel = channel
		s.rpcMu.Unlock()
		var initialStateOnce sync.Once
		publishInitialState := func() {
			initialStateOnce.Do(func() {
				s.publishVideoState(s.VideoState())
				usbState := s.USBState()
				s.publishUSBState(usbState)
				s.usbOnce.Do(func() { go s.monitorUSBState(usbState) })
			})
		}
		channel.OnOpen(publishInitialState)
		channel.OnClose(func() {
			s.rpcMu.Lock()
			if s.rpcChannel == channel {
				s.rpcChannel = nil
			}
			s.rpcMu.Unlock()
		})
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			s.rpcMu.Lock()
			defer s.rpcMu.Unlock()
			_ = channel.SendText(string(s.rpc.Handle(message.Data)))
		})
		if channel.ReadyState() == webrtc.DataChannelStateOpen {
			publishInitialState()
		}
	case "hidrpc", "hidrpc-unreliable-ordered", "hidrpc-unreliable-nonordered":
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			if message.IsString {
				return
			}
			s.hidMu.Lock()
			response, err := s.hid.HandleMessage(message.Data)
			s.hidMu.Unlock()
			if err == nil && len(response) != 0 {
				_ = channel.Send(response)
			}
		})
	}
}

func (s *Session) runMedia(extensionID string) {
	s.logger.Info("connecting to OneKVM media stream")
	connection, err := openMedia(extensionID, s.videoCodec)
	if err != nil {
		s.logger.Warn("could not connect to OneKVM media stream", "error", diagnosticError(err))
		s.setVideoError("no_signal")
		return
	}
	s.logger.Info("connected to OneKVM media stream", "transport", connection.Transport())
	defer connection.Close()
	go func() {
		<-s.ctx.Done()
		_ = connection.Interrupt()
	}()
	for {
		frame, err := connection.ReadFrame()
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
				s.logger.Warn("OneKVM media stream ended with an error", "error", diagnosticError(err))
				s.setVideoError("no_signal")
			}
			return
		}
		s.setVideoState(videoState{Ready: true, Streaming: 1, Width: frame.Width, Height: frame.Height, FPS: float64(time.Second) / float64(frame.Duration)})
		err = s.track.WriteSample(media.Sample{Data: frame.Payload, Duration: frame.Duration})
		frame.Release()
		if err != nil {
			return
		}
	}
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

func marshalRPCNotification(method string, params any) ([]byte, error) {
	return json.Marshal(rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *Session) publishRPCNotification(method string, params any) bool {
	payload, err := marshalRPCNotification(method, params)
	if err != nil {
		return false
	}
	s.rpcMu.Lock()
	defer s.rpcMu.Unlock()
	if s.rpcChannel == nil || s.rpcChannel.ReadyState() != webrtc.DataChannelStateOpen {
		return false
	}
	if err := s.rpcChannel.SendText(string(payload)); err != nil {
		return false
	}
	return true
}

func (s *Session) publishVideoState(state videoState) {
	if !s.publishRPCNotification("videoInputState", state) {
		return
	}
	s.logger.Info("published JetKVM video input state",
		"ready", state.Ready,
		"error", state.Error,
		"width", state.Width,
		"height", state.Height,
	)
}

func (s *Session) USBState() string {
	return readUSBState(defaultUDCClass)
}

func (s *Session) publishUSBState(state string) {
	if !s.publishRPCNotification("usbState", state) {
		return
	}
	s.logger.Info("published JetKVM USB state", "state", state)
}

func (s *Session) monitorUSBState(previous string) {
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

func videoStateChanged(previous, next videoState) bool {
	return previous.Ready != next.Ready ||
		previous.Streaming != next.Streaming ||
		previous.Error != next.Error ||
		previous.Width != next.Width ||
		previous.Height != next.Height ||
		math.Abs(previous.FPS-next.FPS) >= 0.5
}

func (s *Session) setVideoState(state videoState) {
	s.videoMu.Lock()
	changed := videoStateChanged(s.video, state)
	s.video = state
	s.videoMu.Unlock()
	if changed {
		s.publishVideoState(state)
	}
}

func diagnosticChannelLabel(label string) string {
	switch label {
	case "rpc", "hidrpc", "hidrpc-unreliable-ordered", "hidrpc-unreliable-nonordered":
		return label
	default:
		return "other"
	}
}

type offerMediaSummary struct {
	videoSections int
	audioSections int
	dataSections  int
	hasH264       bool
	hasH265       bool
}

func sessionVideoCodec(options SessionOptions) (string, error) {
	offerBytes, err := base64.StdEncoding.DecodeString(options.Offer)
	if err != nil {
		return "", errors.New("decode WebRTC offer")
	}
	var offer webrtc.SessionDescription
	if err := json.Unmarshal(offerBytes, &offer); err != nil || offer.Type != webrtc.SDPTypeOffer {
		return "", errors.New("invalid WebRTC offer")
	}
	media, err := summarizeOfferMedia(&offer)
	if err != nil {
		return "", errors.New("invalid WebRTC offer media")
	}
	active, err := probeVideoCodec(options.ExtensionID)
	if err != nil {
		slog.With("session_id", options.SessionID).Warn(
			"could not read the active OneKVM video codec",
			"error", diagnosticError(err),
		)
		active = ""
	}
	return chooseVideoCodec(active, media)
}

func chooseVideoCodec(active string, media offerMediaSummary) (string, error) {
	switch active {
	case "h265":
		if media.hasH265 {
			return "h265", nil
		}
		return "", errors.New("remote WebRTC offer does not support H.265")
	case "h264":
		if media.hasH264 {
			return "h264", nil
		}
		return "", errors.New("remote WebRTC offer does not support H.264")
	default:
		if media.hasH264 {
			return "h264", nil
		}
		if media.hasH265 {
			return "h265", nil
		}
		return "", errors.New("remote WebRTC offer does not support H.264 or H.265")
	}
}

func offerSupports(media offerMediaSummary, codec string) bool {
	switch codec {
	case "h265":
		return media.hasH265
	case "h264":
		return media.hasH264
	default:
		return false
	}
}

func videoTrackMIME(codec string) (string, error) {
	switch codec {
	case "h264":
		return webrtc.MimeTypeH264, nil
	case "h265":
		return webrtc.MimeTypeH265, nil
	default:
		return "", errors.New("unsupported video codec")
	}
}

func summarizeOfferMedia(offer *webrtc.SessionDescription) (offerMediaSummary, error) {
	parsed, err := offer.Unmarshal()
	if err != nil {
		return offerMediaSummary{}, err
	}
	summary := offerMediaSummary{}
	for _, mediaDescription := range parsed.MediaDescriptions {
		switch mediaDescription.MediaName.Media {
		case "video":
			summary.videoSections++
			for _, attribute := range mediaDescription.Attributes {
				if attribute.Key != "rtpmap" {
					continue
				}
				fields := strings.Fields(attribute.Value)
				if len(fields) != 2 {
					continue
				}
				codec := strings.SplitN(fields[1], "/", 2)[0]
				summary.hasH264 = summary.hasH264 || strings.EqualFold(codec, "H264")
				summary.hasH265 = summary.hasH265 || strings.EqualFold(codec, "H265")
			}
		case "audio":
			summary.audioSections++
		case "application":
			summary.dataSections++
		}
	}
	return summary, nil
}

type transceiverSummary struct {
	count      int
	withMID    int
	withSender int
}

func summarizeTransceivers(transceivers []*webrtc.RTPTransceiver) transceiverSummary {
	summary := transceiverSummary{count: len(transceivers)}
	for _, transceiver := range transceivers {
		if transceiver.Mid() != "" {
			summary.withMID++
		}
		if transceiver.Sender() != nil {
			summary.withSender++
		}
	}
	return summary
}

func diagnosticWebRTCError(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, webrtc.ErrSenderWithNoCodecs):
		return "sender_no_common_codec"
	case errors.Is(err, webrtc.ErrNoCodecsAvailable):
		return "no_local_codecs"
	case errors.Is(err, webrtc.ErrNoRemoteDescription):
		return "remote_description_missing"
	case errors.Is(err, webrtc.ErrIncorrectSignalingState):
		return "incorrect_signaling_state"
	case errors.Is(err, webrtc.ErrConnectionClosed):
		return "connection_closed"
	}

	// Some useful Pion sentinels are private. Match only their constant text
	// and return a fixed code so SDP values (for example, the MID) never reach
	// the log.
	message := err.Error()
	switch {
	case strings.Contains(message, "cannot find transceiver with mid"):
		return "remote_mid_unmatched"
	case strings.Contains(message, "remoteDescription contained media section without mid value"):
		return "remote_mid_missing"
	case strings.Contains(message, "Expected UnifiedPlan, but RemoteDescription is PlanB"):
		return "remote_plan_b"
	case strings.Contains(message, "failed to unmarshal SDP"):
		return "invalid_sdp"
	default:
		return "unclassified"
	}
}

func diagnosticError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 512 {
		return text[:512]
	}
	return text
}

func (s *Session) setVideoError(code string) {
	s.videoMu.Lock()
	state := s.video
	state.Ready = false
	state.Streaming = 0
	state.Error = code
	changed := videoStateChanged(s.video, state)
	s.video = state
	s.videoMu.Unlock()
	if changed {
		s.publishVideoState(state)
	}
}

func validatedICEServers(values []string) ([]webrtc.ICEServer, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > 16 {
		return nil, errors.New("too many ICE servers")
	}
	urls := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if len(value) > 512 || !(strings.HasPrefix(value, "stun:") || strings.HasPrefix(value, "stuns:")) {
			return nil, errors.New("cloud returned an unsupported ICE server")
		}
		urls = append(urls, value)
	}
	return []webrtc.ICEServer{{URLs: urls}}, nil
}

func drainRTCP(ctx context.Context, sender *webrtc.RTPSender) {
	buffer := make([]byte, 1500)
	for {
		if _, _, err := sender.Read(buffer); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		default:
		}
	}
}
