// SPDX-License-Identifier: GPL-2.0-only

package jetcloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const maxResponseBytes = 64 << 10

type Client struct {
	http *http.Client
}

func NewClient() *Client {
	return &Client{http: &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func NewClientWithHTTP(client *http.Client) *Client {
	return &Client{http: client}
}

func (c *Client) ExchangeToken(ctx context.Context, apiURL, temporaryToken string) (string, error) {
	payload, err := json.Marshal(map[string]string{"tempToken": temporaryToken})
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL+"/devices/token", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return "", fmt.Errorf("exchange temporary token: %w", err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("read token response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return "", errors.New("token response is too large")
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("token endpoint returned HTTP %d", response.StatusCode)
	}
	var result struct {
		SecretToken string `json:"secretToken"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.SecretToken == "" || len(result.SecretToken) > 4096 {
		return "", errors.New("token endpoint returned an invalid response")
	}
	return result.SecretToken, nil
}

func (c *Client) Deregister(ctx context.Context, apiURL, deviceID, secretToken string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, apiURL+"/devices/"+deviceID, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+secretToken)
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("deregister device: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	if response.StatusCode == http.StatusNotFound || response.StatusCode >= 200 && response.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("deregister endpoint returned HTTP %d", response.StatusCode)
}
