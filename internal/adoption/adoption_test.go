// SPDX-License-Identifier: GPL-2.0-only

package adoption

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/jetcloud"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/storage"
)

func TestAdoptionCallbackStoresBoundCredential(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)
	tokenServer := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/devices/token" || request.Method != http.MethodPost {
			t.Fatalf("unexpected token request %s %s", request.Method, request.URL.Path)
		}
		_ = json.NewEncoder(response).Encode(map[string]string{"secretToken": "permanent-secret"})
	}))
	defer tokenServer.Close()
	service := &Service{
		DataDir: dir,
		Cloud:   jetcloud.NewClientWithHTTP(tokenServer.Client()),
		Now:     func() time.Time { return now },
		Verify: func(_ context.Context, token, clientID string) (VerifiedIdentity, error) {
			if token != "id-token" || clientID != "client-id" {
				t.Fatalf("unexpected verifier input %q %q", token, clientID)
			}
			return VerifiedIdentity{Audience: "client-id", Subject: "user-sub"}, nil
		},
	}
	begin, err := service.Begin("https://onekvm.example", tokenServer.URL, "https://app.example", "onekvm-test")
	if err != nil {
		t.Fatal(err)
	}
	callback, _ := url.Parse(begin.Fields["returnTo"])
	state := callback.Query().Get("state")
	request := httptest.NewRequest(http.MethodGet, "/adopt?state="+url.QueryEscape(state)+"&tempToken=temp&deviceId=onekvm-test&oidcGoogle=id-token&clientId=client-id", nil)
	response := httptest.NewRecorder()
	service.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("callback returned %d: %s", response.Code, response.Body.String())
	}
	if !strings.HasSuffix(response.Header().Get("Location"), "/devices/onekvm-test/setup") {
		t.Fatalf("unexpected redirect %q", response.Header().Get("Location"))
	}
	credential, err := storage.LoadCredential(dir)
	if err != nil {
		t.Fatal(err)
	}
	if credential.SecretToken != "permanent-secret" || credential.GoogleIdentity != "client-id:user-sub" {
		t.Fatalf("unexpected credential %#v", credential)
	}
	response = httptest.NewRecorder()
	service.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("replayed callback returned %d", response.Code)
	}
}
