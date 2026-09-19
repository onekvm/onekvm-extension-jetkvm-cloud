// SPDX-License-Identifier: GPL-2.0-only

package bridge

import "testing"

func TestValidateICEServers(t *testing.T) {
	t.Parallel()
	servers, err := validatedICEServers([]string{"stun:stun.example:3478"})
	if err != nil || len(servers) != 1 || len(servers[0].URLs) != 1 {
		t.Fatalf("unexpected ICE servers %#v, %v", servers, err)
	}
	for _, value := range []string{"https://example", "turn:turn.example"} {
		if _, err := validatedICEServers([]string{value}); err == nil {
			t.Fatalf("unsupported ICE server %q was accepted", value)
		}
	}
}
