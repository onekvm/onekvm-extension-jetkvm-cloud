// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultMediaSocket = "/run/onekvm/extension-media.sock"
	frameHeaderSize    = 40
	maxFrameBytes      = 8 << 20
)

type mediaFrame struct {
	Duration time.Duration
	Width    uint16
	Height   uint16
	Payload  []byte
}

func readExtensionToken() (string, error) {
	directory := os.Getenv("CREDENTIALS_DIRECTORY")
	if directory == "" {
		return "", errors.New("CREDENTIALS_DIRECTORY is not set")
	}
	data, err := os.ReadFile(filepath.Join(directory, "onekvm-token"))
	if err != nil {
		return "", fmt.Errorf("read OneKVM extension token: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if token == "" || len(token) > 4096 {
		return "", errors.New("OneKVM extension token is invalid")
	}
	return token, nil
}

func openMedia(extensionID string) (net.Conn, error) {
	token, err := readExtensionToken()
	if err != nil {
		return nil, err
	}
	connection, err := net.DialTimeout("unix", defaultMediaSocket, 3*time.Second)
	if err != nil {
		return nil, fmt.Errorf("connect to OneKVM media socket: %w", err)
	}
	subscription := struct {
		Version         int    `json:"version"`
		ExtensionID     string `json:"extension_id"`
		Token           string `json:"token"`
		Video           string `json:"video"`
		Codec           string `json:"codec"`
		FPS             int    `json:"fps"`
		ClientTransport string `json:"client_transport"`
	}{1, extensionID, token, "encoded", "h264", 60, "jetkvm-cloud"}
	encoded, err := json.Marshal(subscription)
	if err != nil {
		connection.Close()
		return nil, err
	}
	encoded = append(encoded, '\n')
	if _, err := connection.Write(encoded); err != nil {
		connection.Close()
		return nil, fmt.Errorf("subscribe to OneKVM media: %w", err)
	}
	return connection, nil
}

func readMediaFrame(reader *bufio.Reader) (mediaFrame, error) {
	header := make([]byte, frameHeaderSize)
	if _, err := io.ReadFull(reader, header); err != nil {
		return mediaFrame{}, err
	}
	if string(header[:4]) != "OKVF" || header[4] != 1 {
		return mediaFrame{}, errors.New("invalid OneKVM media frame header")
	}
	if header[5] != 1 {
		return mediaFrame{}, fmt.Errorf("unexpected media codec ID %d", header[5])
	}
	length := int(binary.BigEndian.Uint32(header[32:36]))
	if length < 1 || length > maxFrameBytes {
		return mediaFrame{}, fmt.Errorf("invalid media frame length %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(reader, payload); err != nil {
		return mediaFrame{}, err
	}
	duration := time.Duration(binary.BigEndian.Uint32(header[24:28])) * time.Microsecond
	if duration <= 0 || duration > time.Second {
		duration = time.Second / 60
	}
	return mediaFrame{
		Duration: duration,
		Width:    binary.BigEndian.Uint16(header[28:30]),
		Height:   binary.BigEndian.Uint16(header[30:32]),
		Payload:  payload,
	}, nil
}
