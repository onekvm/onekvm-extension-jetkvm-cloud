// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadUSBState(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	if state := readUSBState(directory); state != "not attached" {
		t.Fatalf("empty UDC state = %q", state)
	}
	for name, state := range map[string]string{"first": "attached\n", "second": "configured\n"} {
		device := filepath.Join(directory, name)
		if err := os.Mkdir(device, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(device, "state"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if state := readUSBState(directory); state != "configured" {
		t.Fatalf("selected UDC state = %q", state)
	}
}

func TestNormalizeUSBState(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		"configured": "configured",
		"addressed":  "addressed",
		"powered":    "attached",
		"default":    "attached",
		"unknown":    "not attached",
	} {
		if got := normalizeUSBState(input); got != want {
			t.Fatalf("normalizeUSBState(%q) = %q, want %q", input, got, want)
		}
	}
}
