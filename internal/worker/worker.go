// SPDX-License-Identifier: GPL-2.0-only

package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/webrtc/v4"

	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/adoption"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/bridge"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/storage"
)

const extensionID = "cloud-jetkvm"

type Worker struct {
	DataDir  string
	DeviceID string
	APIURL   string
	AppURL   string
	Version  string
	statusMu sync.Mutex
	status   storage.Status
}

func (w *Worker) Run(ctx context.Context) error {
	w.status = storage.Status{State: "Waiting for adoption", DeviceID: w.DeviceID, APIURL: w.APIURL, AppURL: w.AppURL}
	w.publish()
	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			w.updateStatus("Disconnected", false, "")
			return nil
		case <-heartbeat.C:
			w.publish()
		default:
		}
		credential, err := storage.LoadCredential(w.DataDir)
		if err != nil || credential.APIURL != w.APIURL || credential.DeviceID != w.DeviceID {
			w.statusMu.Lock()
			w.status.State = "Waiting for adoption"
			w.status.Connected = false
			w.status.Adopted = err == nil
			if err != nil && !errors.Is(err, context.Canceled) {
				w.status.LastError = ""
			}
			w.statusMu.Unlock()
			w.publish()
			select {
			case <-ctx.Done():
				continue
			case <-time.After(2 * time.Second):
			}
			continue
		}
		w.statusMu.Lock()
		w.status.Adopted = true
		w.statusMu.Unlock()
		if err := w.runConnection(ctx, credential); err != nil && !errors.Is(err, context.Canceled) {
			w.updateStatus("Offline", false, safeError(err))
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func (w *Worker) runConnection(ctx context.Context, credential storage.Credential) error {
	endpoint, err := url.Parse(credential.APIURL)
	if err != nil {
		return errors.New("stored API endpoint is invalid")
	}
	endpoint.Scheme = "wss"
	endpoint.Path = "/"
	w.updateStatus("Connecting", false, "")
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+credential.SecretToken)
	headers.Set("X-Device-ID", credential.DeviceID)
	headers.Set("X-App-Version", w.Version)
	headers.Set("X-Device-SKU", "onekvm")
	dialCtx, cancelDial := context.WithTimeout(ctx, 30*time.Second)
	connection, _, err := websocket.Dial(dialCtx, endpoint.String(), &websocket.DialOptions{HTTPHeader: headers})
	cancelDial()
	if err != nil {
		return fmt.Errorf("connect to cloud signaling: %w", err)
	}
	defer connection.CloseNow()
	connection.SetReadLimit(1 << 20)
	manager := newSessionManager(ctx)
	defer manager.Close()
	writer := &wsWriter{connection: connection}
	w.statusMu.Lock()
	w.status.State = "Online"
	w.status.Connected = true
	w.status.LastError = ""
	w.status.LastConnect = time.Now().UTC()
	w.statusMu.Unlock()
	w.publish()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	errorChannel := make(chan error, 2)
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				err := writer.Ping(runCtx)
				if err != nil {
					errorChannel <- err
					return
				}
				current, loadErr := storage.LoadCredential(w.DataDir)
				if loadErr != nil || current.SecretToken != credential.SecretToken || current.APIURL != credential.APIURL {
					errorChannel <- errors.New("cloud credential changed")
					return
				}
				w.publish()
			}
		}
	}()
	go func() { errorChannel <- w.readMessages(runCtx, connection, writer, manager, credential) }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-errorChannel:
		return err
	}
}

type signalEnvelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type offerData struct {
	SD         string   `json:"sd"`
	IP         string   `json:"ip"`
	ICEServers []string `json:"iceServers"`
	OIDCGoogle string   `json:"OidcGoogle"`
}

func (w *Worker) readMessages(ctx context.Context, connection *websocket.Conn, writer *wsWriter, manager *sessionManager, credential storage.Credential) error {
	for {
		messageType, data, err := connection.Read(ctx)
		if err != nil {
			return err
		}
		if messageType != websocket.MessageText {
			continue
		}
		var envelope signalEnvelope
		if err := json.Unmarshal(data, &envelope); err != nil {
			continue
		}
		switch envelope.Type {
		case "offer":
			var offer offerData
			if err := json.Unmarshal(envelope.Data, &offer); err != nil {
				continue
			}
			go w.acceptOffer(ctx, writer, manager, credential, offer, false)
		case "new-ice-candidate":
			var candidate webrtc.ICECandidateInit
			if json.Unmarshal(envelope.Data, &candidate) == nil {
				manager.AddCandidate(candidate)
			}
		case "":
			var offer offerData
			if json.Unmarshal(data, &offer) == nil && offer.SD != "" {
				go w.acceptOffer(ctx, writer, manager, credential, offer, true)
			}
		}
	}
}

func (w *Worker) acceptOffer(ctx context.Context, writer *wsWriter, manager *sessionManager, credential storage.Credential, offer offerData, legacy bool) {
	if offer.SD == "" || offer.OIDCGoogle == "" {
		return
	}
	verifyCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := adoption.VerifyGoogleIdentity(verifyCtx, offer.OIDCGoogle, credential)
	cancel()
	if err != nil {
		_ = writer.Write(ctx, map[string]string{"error": "cloud session identity verification failed"})
		return
	}
	answer, err := manager.Replace(bridge.SessionOptions{
		Context: ctx, ExtensionID: extensionID, DeviceID: w.DeviceID, Version: w.Version,
		Offer: offer.SD, ICEServers: offer.ICEServers, PublicIP: offer.IP,
		Signal: func(messageType string, data any) error {
			return writer.Write(ctx, map[string]any{"type": messageType, "data": data})
		},
	})
	if err != nil {
		_ = writer.Write(ctx, map[string]string{"error": "could not create WebRTC session"})
		return
	}
	if legacy {
		_ = writer.Write(ctx, map[string]string{"sd": answer})
	} else {
		_ = writer.Write(ctx, map[string]any{"type": "answer", "data": answer})
	}
}

type wsWriter struct {
	mu         sync.Mutex
	connection *websocket.Conn
}

func (w *wsWriter) Write(ctx context.Context, value any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return w.connection.Write(writeCtx, websocket.MessageText, mustJSON(value))
}

func (w *wsWriter) Ping(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return w.connection.Ping(pingCtx)
}

func mustJSON(value any) []byte {
	data, _ := json.Marshal(value)
	return data
}

type sessionManager struct {
	ctx     context.Context
	mu      sync.Mutex
	offerMu sync.Mutex
	current *bridge.Session
	pending []webrtc.ICECandidateInit
}

func newSessionManager(ctx context.Context) *sessionManager {
	return &sessionManager{ctx: ctx}
}

func (m *sessionManager) Replace(options bridge.SessionOptions) (string, error) {
	m.offerMu.Lock()
	defer m.offerMu.Unlock()
	session, answer, err := bridge.NewSession(options)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	previous := m.current
	m.current = session
	pending := m.pending
	m.pending = nil
	m.mu.Unlock()
	if previous != nil {
		previous.Close()
	}
	for _, candidate := range pending {
		_ = session.AddICECandidate(candidate)
	}
	return answer, nil
}

func (m *sessionManager) AddCandidate(candidate webrtc.ICECandidateInit) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current == nil {
		if len(m.pending) < 64 {
			m.pending = append(m.pending, candidate)
		}
		return
	}
	_ = m.current.AddICECandidate(candidate)
}

func (m *sessionManager) Close() {
	m.mu.Lock()
	current := m.current
	m.current = nil
	m.pending = nil
	m.mu.Unlock()
	if current != nil {
		current.Close()
	}
}

func (w *Worker) updateStatus(state string, connected bool, lastError string) {
	w.statusMu.Lock()
	w.status.State = state
	w.status.Connected = connected
	w.status.LastError = lastError
	w.statusMu.Unlock()
	w.publish()
}

func (w *Worker) publish() {
	w.statusMu.Lock()
	status := w.status
	w.statusMu.Unlock()
	_ = storage.SaveStatus(w.DataDir, status)
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 512 {
		text = text[:512]
	}
	return text
}
