// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

type SessionOptions struct {
	Context     context.Context
	ExtensionID string
	DeviceID    string
	Version     string
	Offer       string
	ICEServers  []string
	PublicIP    string
	Signal      func(string, any) error
}

type Session struct {
	ctx       context.Context
	cancel    context.CancelFunc
	pc        *webrtc.PeerConnection
	track     *webrtc.TrackLocalStaticSample
	hid       *HIDClient
	rpc       rpcHandler
	closeOnce sync.Once
	mediaOnce sync.Once
	rpcMu     sync.Mutex
	hidMu     sync.Mutex
	videoMu   sync.RWMutex
	video     videoState
}

func NewSession(options SessionOptions) (*Session, string, error) {
	if options.Signal == nil {
		return nil, "", errors.New("signaling callback is required")
	}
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
	if net.ParseIP(options.PublicIP) != nil {
		if err := settings.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			CIDR: "0.0.0.0/0", External: []string{options.PublicIP}, Mode: webrtc.ICEAddressRewriteAppend, AsCandidateType: webrtc.ICECandidateTypeSrflx,
		}); err != nil {
			hid.Close()
			return nil, "", fmt.Errorf("configure cloud IP candidate: %w", err)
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
		hid.Close()
		return nil, "", err
	}
	track, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "kvm")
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
	session := &Session{
		ctx: ctx, cancel: cancel, pc: pc, track: track, hid: hid,
		video: videoState{Ready: false, Streaming: 0, Error: "no_signal"},
	}
	session.rpc = rpcHandler{deviceID: options.DeviceID, version: options.Version, hid: hid, video: session.VideoState}
	go drainRTCP(ctx, sender)
	pc.OnDataChannel(session.onDataChannel)
	pc.OnICECandidate(func(candidate *webrtc.ICECandidate) {
		if candidate != nil {
			_ = options.Signal("new-ice-candidate", candidate.ToJSON())
		}
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		switch state {
		case webrtc.PeerConnectionStateConnected:
			session.mediaOnce.Do(func() { go session.runMedia(options.ExtensionID) })
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			session.Close()
		}
	})
	offerBytes, err := base64.StdEncoding.DecodeString(options.Offer)
	if err != nil {
		session.Close()
		return nil, "", errors.New("decode WebRTC offer")
	}
	var offer webrtc.SessionDescription
	if err := json.Unmarshal(offerBytes, &offer); err != nil || offer.Type != webrtc.SDPTypeOffer {
		session.Close()
		return nil, "", errors.New("invalid WebRTC offer")
	}
	if err := pc.SetRemoteDescription(offer); err != nil {
		session.Close()
		return nil, "", fmt.Errorf("apply WebRTC offer: %w", err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		session.Close()
		return nil, "", err
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		session.Close()
		return nil, "", err
	}
	answerBytes, err := json.Marshal(pc.LocalDescription())
	if err != nil {
		session.Close()
		return nil, "", err
	}
	return session, base64.StdEncoding.EncodeToString(answerBytes), nil
}

func (s *Session) AddICECandidate(candidate webrtc.ICECandidateInit) error {
	if strings.TrimSpace(candidate.Candidate) == "" {
		return nil
	}
	return s.pc.AddICECandidate(candidate)
}

func (s *Session) Close() {
	s.closeOnce.Do(func() {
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
	switch channel.Label() {
	case "rpc":
		channel.OnMessage(func(message webrtc.DataChannelMessage) {
			s.rpcMu.Lock()
			defer s.rpcMu.Unlock()
			_ = channel.SendText(string(s.rpc.Handle(message.Data)))
		})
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
	connection, err := openMedia(extensionID)
	if err != nil {
		s.setVideoError("no_signal")
		return
	}
	defer connection.Close()
	go func() {
		<-s.ctx.Done()
		_ = connection.Close()
	}()
	reader := bufio.NewReaderSize(connection, 256<<10)
	for {
		frame, err := readMediaFrame(reader)
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
				s.setVideoError("no_signal")
			}
			return
		}
		s.videoMu.Lock()
		s.video = videoState{Ready: true, Streaming: 1, Width: frame.Width, Height: frame.Height, FPS: float64(time.Second) / float64(frame.Duration)}
		s.videoMu.Unlock()
		if err := s.track.WriteSample(media.Sample{Data: frame.Payload, Duration: frame.Duration}); err != nil {
			return
		}
	}
}

func (s *Session) setVideoError(code string) {
	s.videoMu.Lock()
	s.video.Ready = false
	s.video.Streaming = 0
	s.video.Error = code
	s.videoMu.Unlock()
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
