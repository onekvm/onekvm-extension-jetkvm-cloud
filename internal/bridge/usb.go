// SPDX-License-Identifier: GPL-2.0-only

package bridge

import (
	"os"
	"path/filepath"
	"strings"
)

const defaultUDCClass = "/sys/class/udc"

func readUSBState(directory string) string {
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) == 0 {
		return "not attached"
	}
	best := "not attached"
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(directory, entry.Name(), "state"))
		if err != nil {
			continue
		}
		state := normalizeUSBState(strings.TrimSpace(string(data)))
		if usbStatePriority(state) > usbStatePriority(best) {
			best = state
		}
	}
	return best
}

func normalizeUSBState(state string) string {
	switch state {
	case "configured", "suspended", "addressed", "attached", "not attached":
		return state
	case "powered", "default":
		return "attached"
	default:
		return "not attached"
	}
}

func usbStatePriority(state string) int {
	switch state {
	case "configured":
		return 5
	case "suspended":
		return 4
	case "addressed":
		return 3
	case "attached":
		return 2
	default:
		return 1
	}
}
