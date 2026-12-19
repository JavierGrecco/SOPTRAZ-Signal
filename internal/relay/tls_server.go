package relay

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"
)

const (
	RelayTLSReadHeaderTimeout = 5 * time.Second
	RelayTLSReadTimeout       = 15 * time.Second
	RelayTLSWriteTimeout      = 15 * time.Second
	RelayTLSIdleTimeout       = 60 * time.Second
	RelayTLSMaxHeaderBytes    = 16 << 10
)

// NewTLSRelayServer validates the certificate/key pair and creates an HTTPS
// server with bounded header/body timeouts. It does not start listening.
// Call ListenAndServeTLS with empty file arguments to use the loaded pair.
func NewTLSRelayServer(address, certificateFile, privateKeyFile string, handler http.Handler) (*http.Server, error) {
	if strings.TrimSpace(address) == "" {
		return nil, errors.New("Relay listen address is required")
	}
	if _, _, err := net.SplitHostPort(address); err != nil {
		return nil, errors.New("Relay listen address must include host and port")
	}
	if strings.TrimSpace(certificateFile) == "" || strings.TrimSpace(privateKeyFile) == "" {
		return nil, errors.New("TLS certificate and private key files are required")
	}
	if handler == nil {
		return nil, errors.New("Relay HTTP handler is required")
	}
	certificateInfo, err := os.Lstat(certificateFile)
	if err != nil {
		return nil, errors.New("cannot inspect TLS certificate file")
	}
	if !certificateInfo.Mode().IsRegular() || certificateInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("TLS certificate path must be a regular file, not a symlink")
	}
	keyInfo, err := os.Lstat(privateKeyFile)
	if err != nil {
		return nil, errors.New("cannot inspect TLS private key file")
	}
	if !keyInfo.Mode().IsRegular() || keyInfo.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("TLS private key path must be a regular file, not a symlink")
	}
	// On Unix, reject group/world-readable private keys. Windows deployments
	// must restrict the key file with filesystem ACLs to the Relay service.
	if runtime.GOOS != "windows" && keyInfo.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("TLS private key file must not be accessible by group or others")
	}
	certificate, err := tls.LoadX509KeyPair(certificateFile, privateKeyFile)
	if err != nil {
		return nil, errors.New("TLS certificate and private key could not be loaded as a matching pair")
	}
	return &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: RelayTLSReadHeaderTimeout,
		ReadTimeout:       RelayTLSReadTimeout,
		WriteTimeout:      RelayTLSWriteTimeout,
		IdleTimeout:       RelayTLSIdleTimeout,
		MaxHeaderBytes:    RelayTLSMaxHeaderBytes,
		TLSConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{certificate},
		},
	}, nil
}
