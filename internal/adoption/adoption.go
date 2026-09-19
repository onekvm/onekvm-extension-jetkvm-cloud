// SPDX-License-Identifier: GPL-2.0-only

package adoption

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/config"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/jetcloud"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/storage"
)

const adoptionLifetime = 10 * time.Minute

type BeginResult struct {
	FormAction string            `json:"form_action"`
	Fields     map[string]string `json:"fields"`
}

type VerifiedIdentity struct {
	Audience string
	Subject  string
}

type VerifyFunc func(context.Context, string, string) (VerifiedIdentity, error)

type Service struct {
	DataDir string
	Cloud   *jetcloud.Client
	Now     func() time.Time
	Verify  VerifyFunc
}

func New(dataDir string) *Service {
	return &Service{DataDir: dataDir, Cloud: jetcloud.NewClient(), Now: time.Now, Verify: verifyGoogle}
}

func (s *Service) Begin(origin, apiURL, appURL, deviceID string) (BeginResult, error) {
	origin, err := config.CallbackOrigin(origin)
	if err != nil {
		return BeginResult{}, err
	}
	apiURL, err = config.SecureOrigin(apiURL)
	if err != nil {
		return BeginResult{}, fmt.Errorf("API endpoint: %w", err)
	}
	appURL, err = config.SecureOrigin(appURL)
	if err != nil {
		return BeginResult{}, fmt.Errorf("app endpoint: %w", err)
	}
	if deviceID == "" {
		return BeginResult{}, errors.New("device ID is empty")
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return BeginResult{}, fmt.Errorf("generate adoption state: %w", err)
	}
	state := base64.RawURLEncoding.EncodeToString(random[:])
	digest := sha256.Sum256([]byte(state))
	if err := storage.SaveAdoption(s.DataDir, storage.Adoption{
		StateHash: hex.EncodeToString(digest[:]),
		DeviceID:  deviceID,
		APIURL:    apiURL,
		AppURL:    appURL,
		Expires:   s.Now().Add(adoptionLifetime).UTC(),
	}); err != nil {
		return BeginResult{}, fmt.Errorf("save adoption state: %w", err)
	}
	callback := origin + "/plugins/cloud-jetkvm/callback/adopt?state=" + url.QueryEscape(state)
	return BeginResult{
		FormAction: apiURL + "/oidc/google",
		Fields: map[string]string{
			"deviceId": deviceID,
			"returnTo": callback,
		},
	}, nil
}

func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(s.handleCallback)
}

func (s *Service) handleCallback(response http.ResponseWriter, request *http.Request) {
	secureHeaders(response.Header())
	if request.Method != http.MethodGet || request.URL.Path != "/adopt" {
		http.Error(response, "not found", http.StatusNotFound)
		return
	}
	query := request.URL.Query()
	state := query.Get("state")
	temporaryToken := query.Get("tempToken")
	deviceID := query.Get("deviceId")
	idToken := query.Get("oidcGoogle")
	clientID := query.Get("clientId")
	if state == "" || temporaryToken == "" || deviceID == "" || idToken == "" || clientID == "" ||
		len(state) > 256 || len(temporaryToken) > 4096 || len(deviceID) > 128 || len(idToken) > 16384 || len(clientID) > 4096 {
		s.writeResult(response, http.StatusBadRequest, "JetKVM Cloud adoption failed", "The callback is missing required data. Start device adoption again from OneKVM.")
		return
	}
	adoption, err := storage.ConsumeAdoption(s.DataDir, state, s.Now())
	if err != nil || adoption.DeviceID != deviceID {
		s.writeResult(response, http.StatusBadRequest, "JetKVM Cloud adoption failed", "The adoption request is invalid or has expired. Start device adoption again from OneKVM.")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 12*time.Second)
	defer cancel()
	identity, err := s.Verify(ctx, idToken, clientID)
	if err != nil {
		s.writeResult(response, http.StatusBadRequest, "JetKVM Cloud adoption failed", "The cloud identity could not be verified. Start device adoption again.")
		return
	}
	secretToken, err := s.Cloud.ExchangeToken(ctx, adoption.APIURL, temporaryToken)
	if err != nil {
		s.writeResult(response, http.StatusBadGateway, "JetKVM Cloud adoption failed", "The temporary cloud token could not be exchanged. Start device adoption again.")
		return
	}
	credential := storage.Credential{
		APIURL:         adoption.APIURL,
		AppURL:         adoption.AppURL,
		DeviceID:       adoption.DeviceID,
		SecretToken:    secretToken,
		GoogleIdentity: identity.Audience + ":" + identity.Subject,
		GoogleClientID: clientID,
		CreatedAt:      s.Now().UTC(),
	}
	if err := storage.SaveCredential(s.DataDir, credential); err != nil {
		s.writeResult(response, http.StatusInternalServerError, "JetKVM Cloud adoption failed", "The device credential could not be stored securely.")
		return
	}
	target := strings.TrimSuffix(adoption.AppURL, "/") + "/devices/" + url.PathEscape(deviceID) + "/setup"
	http.Redirect(response, request, target, http.StatusSeeOther)
}

func verifyGoogle(ctx context.Context, rawToken, clientID string) (VerifiedIdentity, error) {
	provider, err := oidc.NewProvider(ctx, "https://accounts.google.com")
	if err != nil {
		return VerifiedIdentity{}, fmt.Errorf("discover Google OIDC: %w", err)
	}
	token, err := provider.Verifier(&oidc.Config{ClientID: clientID}).Verify(ctx, rawToken)
	if err != nil {
		return VerifiedIdentity{}, errors.New("verify Google ID token")
	}
	if token.Subject == "" || len(token.Audience) == 0 || token.Audience[0] == "" {
		return VerifiedIdentity{}, errors.New("Google ID token is missing identity claims")
	}
	return VerifiedIdentity{Audience: token.Audience[0], Subject: token.Subject}, nil
}

func secureHeaders(header http.Header) {
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
}

var resultTemplate = template.Must(template.New("result").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:42rem;margin:4rem auto;padding:0 1.25rem;color:#202124}h1{font-size:1.5rem}p{color:#5f6368}</style></head>
<body><h1>{{.Title}}</h1><p>{{.Message}}</p></body></html>`))

func (s *Service) writeResult(response http.ResponseWriter, status int, title, message string) {
	response.Header().Set("Content-Type", "text/html; charset=utf-8")
	response.WriteHeader(status)
	_ = resultTemplate.Execute(response, struct{ Title, Message string }{title, message})
}

func VerifyGoogleIdentity(ctx context.Context, rawToken string, credential storage.Credential) error {
	identity, err := verifyGoogle(ctx, rawToken, credential.GoogleClientID)
	if err != nil {
		return err
	}
	if identity.Audience+":"+identity.Subject != credential.GoogleIdentity {
		return errors.New("Google identity does not match the adopting user")
	}
	return nil
}
