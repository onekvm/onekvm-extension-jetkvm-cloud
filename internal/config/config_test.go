// SPDX-License-Identifier: GPL-2.0-only

package config

import "testing"

func TestSecureOrigin(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"http://cloud.example", "https://user@cloud.example", "https://cloud.example/path", "https://cloud.example/?x=1",
	} {
		if _, err := SecureOrigin(bad); err == nil {
			t.Fatalf("SecureOrigin(%q) unexpectedly succeeded", bad)
		}
	}
	got, err := SecureOrigin(" https://cloud.example/ ")
	if err != nil || got != "https://cloud.example" {
		t.Fatalf("SecureOrigin returned %q, %v", got, err)
	}
}

func TestEndpoints(t *testing.T) {
	t.Parallel()
	official := Config{ServiceEnabled: true, EndpointMode: "official"}
	api, app := official.Endpoints()
	if api != OfficialAPIURL || app != OfficialAppURL {
		t.Fatalf("unexpected official endpoints %q, %q", api, app)
	}
	custom := Config{ServiceEnabled: true, EndpointMode: "custom", CustomAPIURL: "https://api.example", CustomAppURL: "https://app.example"}
	if err := custom.Validate(); err != nil {
		t.Fatal(err)
	}
	api, app = custom.Endpoints()
	if api != custom.CustomAPIURL || app != custom.CustomAppURL {
		t.Fatalf("unexpected custom endpoints %q, %q", api, app)
	}
}
