package web

import (
	"testing"
	"time"
)

func TestLoginLimiter(t *testing.T) {
	lim := NewLoginLimiter(3, 1*time.Minute)
	ip := "203.0.113.10"

	for i := 0; i < 3; i++ {
		if !lim.Allow(ip) {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
		lim.RecordFailure(ip)
	}
	if lim.Allow(ip) {
		t.Fatal("4th attempt should be blocked after 3 failures")
	}

	lim.Reset(ip)
	if !lim.Allow(ip) {
		t.Fatal("should be allowed after Reset")
	}
}
