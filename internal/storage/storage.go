// SPDX-License-Identifier: GPL-2.0-only

package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	identityFile   = "identity.json"
	credentialFile = "credential.json"
	adoptionFile   = "adoption.json"
	statusFile     = "runtime-status.json"
)

var fileMu sync.Mutex

type Identity struct {
	DeviceID string `json:"device_id"`
}

type Credential struct {
	APIURL         string    `json:"api_url"`
	AppURL         string    `json:"app_url"`
	DeviceID       string    `json:"device_id"`
	SecretToken    string    `json:"secret_token"`
	GoogleIdentity string    `json:"google_identity"`
	GoogleClientID string    `json:"google_client_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type Adoption struct {
	StateHash string    `json:"state_hash"`
	DeviceID  string    `json:"device_id"`
	APIURL    string    `json:"api_url"`
	AppURL    string    `json:"app_url"`
	Expires   time.Time `json:"expires_at"`
}

type Status struct {
	State       string    `json:"state"`
	Connected   bool      `json:"connected"`
	Adopted     bool      `json:"adopted"`
	DeviceID    string    `json:"device_id"`
	APIURL      string    `json:"api_url"`
	AppURL      string    `json:"app_url"`
	LastError   string    `json:"last_error,omitempty"`
	LastConnect time.Time `json:"last_connected_at,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func DataDir() (string, error) {
	dir := os.Getenv("ONEKVM_EXTENSION_DATA")
	if dir == "" {
		return "", errors.New("ONEKVM_EXTENSION_DATA is not set")
	}
	info, err := os.Stat(dir)
	if err == nil && info.IsDir() && info.Mode().Perm() == 0o700 {
		return dir, nil
	}
	if err := withUserdataWrite(dir, func() error {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		return os.Chmod(dir, 0o700)
	}); err != nil {
		return "", fmt.Errorf("secure data directory: %w", err)
	}
	return dir, nil
}

func SocketDir() (string, error) {
	dir := os.Getenv("ONEKVM_EXTENSION_SOCKET")
	if dir == "" {
		return "", errors.New("ONEKVM_EXTENSION_SOCKET is not set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create socket directory: %w", err)
	}
	return dir, nil
}

func LoadOrCreateIdentity(dir string) (Identity, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	var identity Identity
	err := readJSON(filepath.Join(dir, identityFile), &identity)
	if err == nil {
		if identity.DeviceID == "" {
			return Identity{}, errors.New("stored device ID is empty")
		}
		return identity, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Identity{}, fmt.Errorf("load device identity: %w", err)
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Identity{}, fmt.Errorf("generate device ID: %w", err)
	}
	identity.DeviceID = "onekvm-" + hex.EncodeToString(random[:])
	if err := writeJSONAtomic(filepath.Join(dir, identityFile), identity, 0o600); err != nil {
		return Identity{}, fmt.Errorf("save device identity: %w", err)
	}
	return identity, nil
}

func LoadCredential(dir string) (Credential, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	var credential Credential
	if err := readJSON(filepath.Join(dir, credentialFile), &credential); err != nil {
		return Credential{}, err
	}
	if credential.APIURL == "" || credential.DeviceID == "" || credential.SecretToken == "" || credential.GoogleIdentity == "" || credential.GoogleClientID == "" {
		return Credential{}, errors.New("stored cloud credential is incomplete")
	}
	return credential, nil
}

func SaveCredential(dir string, credential Credential) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	return writeJSONAtomic(filepath.Join(dir, credentialFile), credential, 0o600)
}

func RemoveCredential(dir string) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	path := filepath.Join(dir, credentialFile)
	err := withUserdataWrite(path, func() error { return os.Remove(path) })
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func SaveAdoption(dir string, adoption Adoption) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	return writeJSONAtomic(filepath.Join(dir, adoptionFile), adoption, 0o600)
}

func ConsumeAdoption(dir, state string, now time.Time) (Adoption, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	path := filepath.Join(dir, adoptionFile)
	var adoption Adoption
	if err := readJSON(path, &adoption); err != nil {
		return Adoption{}, err
	}
	provided := sha256.Sum256([]byte(state))
	expected, err := hex.DecodeString(adoption.StateHash)
	if err != nil || len(expected) != sha256.Size || subtle.ConstantTimeCompare(expected, provided[:]) != 1 {
		return Adoption{}, errors.New("invalid adoption state")
	}
	if now.After(adoption.Expires) {
		_ = withUserdataWrite(path, func() error { return os.Remove(path) })
		return Adoption{}, errors.New("adoption state expired")
	}
	if err := withUserdataWrite(path, func() error { return os.Remove(path) }); err != nil {
		return Adoption{}, fmt.Errorf("consume adoption state: %w", err)
	}
	return adoption, nil
}

func SaveStatus(dir string, status Status) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	status.UpdatedAt = time.Now().UTC()
	return writeJSONAtomic(filepath.Join(statusDir(dir), statusFile), status, 0o600)
}

func LoadStatus(dir string) (Status, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	var status Status
	if err := readJSON(filepath.Join(statusDir(dir), statusFile), &status); err != nil {
		return Status{}, err
	}
	return status, nil
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}
	return nil
}

func writeJSONAtomic(path string, value any, mode os.FileMode) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return withUserdataWrite(path, func() error { return replaceFile(path, data, mode) })
}

func replaceFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	temporary, err := os.CreateTemp(dir, ".onekvm-tmp-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}
