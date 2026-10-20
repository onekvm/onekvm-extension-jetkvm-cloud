// SPDX-License-Identifier: GPL-2.0-only

package worker

import (
	"strings"
	"testing"

	"github.com/pion/webrtc/v4"
)

func TestValidateOffer(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		offer offerData
		valid bool
	}{
		{name: "complete", offer: offerData{SD: "sensitive-sdp", OIDCGoogle: "sensitive-token"}, valid: true},
		{name: "missing description", offer: offerData{OIDCGoogle: "sensitive-token"}},
		{name: "missing identity token", offer: offerData{SD: "sensitive-sdp"}},
	} {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := validateOffer(test.offer)
			if (err == nil) != test.valid {
				t.Fatalf("validateOffer() error = %v, valid = %v", err, test.valid)
			}
			if err != nil && (contains(err.Error(), test.offer.SD) || contains(err.Error(), test.offer.OIDCGoogle)) {
				t.Fatalf("validation error leaked offer data: %q", err)
			}
		})
	}
}

func TestSessionManagerRejectsExcessQueuedCandidates(t *testing.T) {
	t.Parallel()
	manager := newSessionManager(t.Context())
	for range 64 {
		if err := manager.AddCandidate(candidateForTest()); err != nil {
			t.Fatalf("queue candidate: %v", err)
		}
	}
	if err := manager.AddCandidate(candidateForTest()); err == nil {
		t.Fatal("expected candidate queue limit error")
	}
}

func candidateForTest() webrtc.ICECandidateInit {
	return webrtc.ICECandidateInit{Candidate: "sensitive-candidate"}
}

func contains(text, value string) bool {
	return value != "" && strings.Contains(text, value)
}
