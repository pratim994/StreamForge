package config

import (
	"testing"
)

func TestLoadDefaultsAndPort(t *testing.T) {
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("PORT", "8123")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8123" {
		t.Fatalf("Addr = %q", c.Addr)
	}
	if c.ReadHeaderTimeout <= 0 || c.ReadTimeout <= 0 || c.WriteTimeout <= 0 {
		t.Fatal("expected positive server timeouts")
	}
}

func TestLoadRejectsInvalidTimeout(t *testing.T) {
	t.Setenv("HTTP_READ_TIMEOUT", "not-a-duration")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid timeout error")
	}
}
