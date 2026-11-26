package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordHashVerification(t *testing.T) {
	hash, err := hashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("unexpected hash format: %q", hash)
	}
	if !verifyPassword(hash, "correct horse battery staple") {
		t.Fatal("valid password did not verify")
	}
	if verifyPassword(hash, "wrong password") {
		t.Fatal("invalid password verified")
	}
}

func TestAccessTokenValidation(t *testing.T) {
	s := New(nil, Config{SigningKey: []byte(strings.Repeat("s", 32)), Issuer: "issuer", Audience: "audience", AccessTTL: time.Minute})
	pair, _, err := s.issue("user-id")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.ValidateAccess(pair.AccessToken)
	if err != nil || id != "user-id" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if _, err = s.ValidateAccess(pair.AccessToken + "x"); err == nil {
		t.Fatal("tampered token accepted")
	}
}

func TestEmailValidation(t *testing.T) {
	for _, email := range []string{"a@example.com", "first.last+tag@media.test"} {
		if !validEmail(email) {
			t.Errorf("rejected %q", email)
		}
	}
	for _, email := range []string{"", "missing-at", "@example.com", "a@b", "a b@example.com"} {
		if validEmail(email) {
			t.Errorf("accepted %q", email)
		}
	}
}
