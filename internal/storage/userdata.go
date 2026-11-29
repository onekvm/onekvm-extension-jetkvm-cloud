// SPDX-License-Identifier: GPL-2.0-only

package storage

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Status changes are transient and should not remount userdata.
func statusDir(dataDir string) string {
	if dir := os.Getenv("ONEKVM_EXTENSION_SOCKET"); filepath.IsAbs(dir) {
		return dir
	}
	return dataDir
}

func withUserdataWrite(path string, save func() error) error {
	root := os.Getenv("ONEKVM_EXTENSION_DATA")
	relative, err := filepath.Rel(root, path)
	if runtime.GOOS != "linux" || os.Getenv("ONEKVM_EXTENSION_ID") != "cloud-jetkvm" ||
		!filepath.IsAbs(root) || err != nil || !filepath.IsLocal(relative) {
		return save()
	}

	conn, err := net.DialTimeout("unix", "/run/onekvm/extension-userdata-write.sock", 15*time.Second)
	if err != nil {
		return fmt.Errorf("open userdata write transaction: %w", err)
	}
	defer conn.Close()

	reader := bufio.NewReaderSize(conn, 128)
	ack := func() error {
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return err
		}
		if string(line) != "ok\n" {
			return fmt.Errorf("userdata write request replied %q", line)
		}
		return nil
	}
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{'W'}); err != nil {
		return err
	}
	if err := ack(); err != nil {
		return err
	}
	saveErr := save()
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		return errors.Join(saveErr, err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return errors.Join(saveErr, err)
	}
	return errors.Join(saveErr, ack())
}
