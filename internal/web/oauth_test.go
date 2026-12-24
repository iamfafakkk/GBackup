package web

import (
	"testing"
	"time"
)

func TestOAuthStateRoundTrip(t *testing.T) {
	s := &Server{auth: AuthConfig{Secret: []byte("test-secret")}}
	state := s.signOAuthState("dest123", time.Now().Add(time.Minute))
	id, ok := s.verifyOAuthState(state)
	if !ok || id != "dest123" {
		t.Fatalf("expected dest123, got %q ok=%v", id, ok)
	}

	if _, ok := s.verifyOAuthState(state + "x"); ok {
		t.Fatal("tampered state should fail")
	}

	other := &Server{auth: AuthConfig{Secret: []byte("other-secret")}}
	if _, ok := other.verifyOAuthState(state); ok {
		t.Fatal("state signed with different secret should fail")
	}

	expired := s.signOAuthState("dest123", time.Now().Add(-time.Second))
	if _, ok := s.verifyOAuthState(expired); ok {
		t.Fatal("expired state should fail")
	}
}
