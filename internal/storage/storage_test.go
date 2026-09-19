// SPDX-License-Identifier: GPL-2.0-only

package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIdentityIsStableAndPrivate(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first != second || len(first.DeviceID) != len("onekvm-")+32 {
		t.Fatalf("unexpected identities: %#v %#v", first, second)
	}
	info, err := os.Stat(filepath.Join(dir, identityFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity mode is %o", info.Mode().Perm())
	}
}

func TestConsumeAdoptionIsSingleUse(t *testing.T) {
	dir := t.TempDir()
	state := "secret-state"
	digest := sha256.Sum256([]byte(state))
	adoption := Adoption{StateHash: hex.EncodeToString(digest[:]), DeviceID: "onekvm-test", Expires: time.Now().Add(time.Minute)}
	if err := SaveAdoption(dir, adoption); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeAdoption(dir, "wrong", time.Now()); err == nil {
		t.Fatal("wrong state was accepted")
	}
	got, err := ConsumeAdoption(dir, state, time.Now())
	if err != nil || got.DeviceID != adoption.DeviceID {
		t.Fatalf("consume returned %#v, %v", got, err)
	}
	if _, err := ConsumeAdoption(dir, state, time.Now()); err == nil {
		t.Fatal("adoption state was reusable")
	}
}
