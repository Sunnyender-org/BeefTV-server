package common

import (
	"crypto/tls"
	"testing"
)

func TestNewTLSClientConfig(t *testing.T) {
	old := TLSInsecureSkipVerify
	t.Cleanup(func() {
		TLSInsecureSkipVerify = old
	})

	TLSInsecureSkipVerify = false
	config := NewTLSClientConfig("smtp.example.com")
	if config.ServerName != "smtp.example.com" {
		t.Fatalf("ServerName = %q, want smtp.example.com", config.ServerName)
	}
	if config.MinVersion < tls.VersionTLS12 {
		t.Fatalf("MinVersion = %#x, want TLS 1.2 or newer", config.MinVersion)
	}
	if config.InsecureSkipVerify {
		t.Fatal("default TLS client config must verify certificates")
	}
	if TransportTLSClientConfig() != nil {
		t.Fatal("transport TLS config should be nil when insecure mode is disabled")
	}

	TLSInsecureSkipVerify = true
	config = NewTLSClientConfig("")
	if !config.InsecureSkipVerify {
		t.Fatal("explicit insecure mode should be reflected in TLS config")
	}
	if TransportTLSClientConfig() == nil {
		t.Fatal("transport TLS config should exist when insecure mode is enabled")
	}
}
