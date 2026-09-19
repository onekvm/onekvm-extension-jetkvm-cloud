// SPDX-License-Identifier: GPL-2.0-only

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/adoption"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/config"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/jetcloud"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/storage"
	"github.com/onekvm/onekvm-extension-jetkvm-cloud/internal/worker"
)

var version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "onekvm-extension-jetkvm-cloud: %v\n", err)
		os.Exit(1)
	}
}

func run(arguments []string) error {
	switch {
	case len(arguments) == 1 && arguments[0] == "--health":
		return health()
	case len(arguments) >= 2 && arguments[0] == "command":
		return command(arguments[1:])
	case len(arguments) == 0:
		return daemon()
	default:
		return errors.New("usage: onekvm-extension-jetkvm-cloud [--health|command <status|begin-adoption|disconnect>]")
	}
}

func daemon() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	dataDir, err := storage.DataDir()
	if err != nil {
		return err
	}
	socketDir, err := storage.SocketDir()
	if err != nil {
		return err
	}
	identity, err := storage.LoadOrCreateIdentity(dataDir)
	if err != nil {
		return err
	}
	apiURL, appURL := cfg.Endpoints()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	callback := adoption.New(dataDir)
	socketPath := filepath.Join(socketDir, "provider.sock")
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("listen on callback socket: %w", err)
	}
	// The extension owns the socket, while Core reaches it through the shared
	// onekvm-extension group added to the Core service.
	if err := os.Chmod(socketPath, 0o660); err != nil {
		listener.Close()
		return fmt.Errorf("secure callback socket: %w", err)
	}
	server := &http.Server{
		Handler:           callback.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	serverErrors := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
		}
	}()
	cloudWorker := &worker.Worker{DataDir: dataDir, DeviceID: identity.DeviceID, APIURL: apiURL, AppURL: appURL, Version: version}
	workerErrors := make(chan error, 1)
	go func() { workerErrors <- cloudWorker.Run(ctx) }()
	select {
	case <-ctx.Done():
	case err := <-serverErrors:
		cancel()
		return fmt.Errorf("callback server: %w", err)
	case err := <-workerErrors:
		cancel()
		return err
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	_ = server.Shutdown(shutdownCtx)
	_ = os.Remove(socketPath)
	return nil
}

func command(arguments []string) error {
	dataDir, err := storage.DataDir()
	if err != nil {
		return err
	}
	switch arguments[0] {
	case "status":
		if len(arguments) != 1 {
			return errors.New("status accepts no arguments")
		}
		status, err := storage.LoadStatus(dataDir)
		if errors.Is(err, os.ErrNotExist) {
			identity, identityErr := storage.LoadOrCreateIdentity(dataDir)
			if identityErr != nil {
				return identityErr
			}
			cfg, configErr := config.Load()
			if configErr != nil {
				return configErr
			}
			apiURL, appURL := cfg.Endpoints()
			status = storage.Status{State: "Waiting for adoption", DeviceID: identity.DeviceID, APIURL: apiURL, AppURL: appURL}
		} else if err != nil {
			return err
		}
		return writeJSON(status)
	case "begin-adoption":
		if len(arguments) != 2 {
			return errors.New("begin-adoption requires the OneKVM origin")
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		identity, err := storage.LoadOrCreateIdentity(dataDir)
		if err != nil {
			return err
		}
		apiURL, appURL := cfg.Endpoints()
		result, err := adoption.New(dataDir).Begin(arguments[1], apiURL, appURL, identity.DeviceID)
		if err != nil {
			return err
		}
		return writeJSON(result)
	case "disconnect":
		if len(arguments) != 1 {
			return errors.New("disconnect accepts no arguments")
		}
		credential, err := storage.LoadCredential(dataDir)
		if errors.Is(err, os.ErrNotExist) {
			return writeJSON(map[string]string{"status": "not_adopted"})
		}
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if err := jetcloud.NewClient().Deregister(ctx, credential.APIURL, credential.DeviceID, credential.SecretToken); err != nil {
			return err
		}
		if err := storage.RemoveCredential(dataDir); err != nil {
			return err
		}
		_ = storage.SaveStatus(dataDir, storage.Status{State: "Waiting for adoption", DeviceID: credential.DeviceID, APIURL: credential.APIURL, AppURL: credential.AppURL})
		return writeJSON(map[string]string{"status": "disconnected"})
	default:
		return fmt.Errorf("unknown command %q", arguments[0])
	}
}

func health() error {
	dataDir, err := storage.DataDir()
	if err != nil {
		return err
	}
	status, err := storage.LoadStatus(dataDir)
	if err != nil {
		return err
	}
	if status.UpdatedAt.IsZero() || time.Since(status.UpdatedAt) > 2*time.Minute {
		return errors.New("cloud worker status is stale")
	}
	return nil
}

func writeJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(true)
	return encoder.Encode(value)
}
