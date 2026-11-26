package cache

import "testing"

func TestOpenParsesUpstashStyleTLSURL(t *testing.T) {
	client, err := Open("rediss://default:synthetic-token@example.invalid:6380")
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.client.Options().TLSConfig == nil {
		t.Fatal("rediss URL did not enable TLS")
	}
}
