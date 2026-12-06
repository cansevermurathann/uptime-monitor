package main

import (
	"crypto/tls"
	"errors"
	"net/http"
)

func parseMinimumTLSVersion(value string) (uint16, error) {
	switch value {
	case "":
		return 0, nil
	case "1.2":
		return tls.VersionTLS12, nil
	case "1.3":
		return tls.VersionTLS13, nil
	default:
		return 0, errors.New("min-tls-version must be 1.2 or 1.3 (or empty for Go defaults)")
	}
}

// Keep CA trust, client certificates, and all other TLS settings. Cloning also
// isolates any TLS config inherited from the default HTTP transport.
func setMinimumTLSVersion(transport *http.Transport, version uint16) {
	if version == 0 {
		return
	}
	config := transport.TLSClientConfig
	if config == nil {
		config = &tls.Config{}
	} else {
		config = config.Clone()
	}
	config.MinVersion = version
	transport.TLSClientConfig = config
}
