package common

import "crypto/tls"

func NewTLSClientConfig(serverName string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         serverName,
		InsecureSkipVerify: TLSInsecureSkipVerify, // #nosec G402 -- explicit emergency override, disabled by default and warned at startup.
	}
}

func TransportTLSClientConfig() *tls.Config {
	if !TLSInsecureSkipVerify {
		return nil
	}
	return NewTLSClientConfig("")
}
