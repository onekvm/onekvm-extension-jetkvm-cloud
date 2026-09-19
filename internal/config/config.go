// SPDX-License-Identifier: GPL-2.0-only

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	OfficialAPIURL = "https://api.jetkvm.com"
	OfficialAppURL = "https://app.jetkvm.com"
)

type Config struct {
	ServiceEnabled bool   `json:"service_enabled"`
	EndpointMode   string `json:"endpoint_mode"`
	CustomAPIURL   string `json:"custom_api_url"`
	CustomAppURL   string `json:"custom_app_url"`
}

func Load() (Config, error) {
	dir := os.Getenv("ONEKVM_EXTENSION_CONFIG")
	if dir == "" {
		return Config{}, errors.New("ONEKVM_EXTENSION_CONFIG is not set")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return Config{}, fmt.Errorf("read config.json: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config.json: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if !c.ServiceEnabled {
		return errors.New("service is disabled")
	}
	switch c.EndpointMode {
	case "official":
		return nil
	case "custom":
		if _, err := SecureOrigin(c.CustomAPIURL); err != nil {
			return fmt.Errorf("custom_api_url: %w", err)
		}
		if _, err := SecureOrigin(c.CustomAppURL); err != nil {
			return fmt.Errorf("custom_app_url: %w", err)
		}
		return nil
	default:
		return errors.New("endpoint_mode must be official or custom")
	}
}

func (c Config) Endpoints() (apiURL, appURL string) {
	if c.EndpointMode == "custom" {
		api, _ := SecureOrigin(c.CustomAPIURL)
		app, _ := SecureOrigin(c.CustomAppURL)
		return api, app
	}
	return OfficialAPIURL, OfficialAppURL
}

func SecureOrigin(raw string) (string, error) {
	if len(raw) > 512 {
		return "", errors.New("URL is too long")
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", errors.New("invalid URL")
	}
	if parsed.Scheme != "https" || parsed.Host == "" {
		return "", errors.New("a HTTPS origin is required")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("credentials, query, and fragment are not allowed")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", errors.New("path is not allowed")
	}
	parsed.Path = ""
	return strings.TrimSuffix(parsed.String(), "/"), nil
}

func CallbackOrigin(raw string) (string, error) {
	if len(raw) > 512 {
		return "", errors.New("origin is too long")
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return "", errors.New("invalid OneKVM origin")
	}
	if parsed.Scheme != "https" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("OneKVM origin must be a clean HTTPS origin")
	}
	parsed.Path = ""
	return strings.TrimSuffix(parsed.String(), "/"), nil
}
