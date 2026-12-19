package relay

import (
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeTLSKeyPairForTest(t *testing.T) (string, string) {
	t.Helper()
	testServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer testServer.Close()

	certificate := testServer.TLS.Certificates[0]
	if len(certificate.Certificate) == 0 {
		t.Fatal("test TLS server did not expose a certificate")
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(certificate.PrivateKey)
	if err != nil {
		t.Fatalf("marshal test TLS private key: %v", err)
	}
	root := t.TempDir()
	certificateFile := filepath.Join(root, "relay-cert.pem")
	privateKeyFile := filepath.Join(root, "relay-key.pem")
	if err := os.WriteFile(certificateFile, pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certificate.Certificate[0],
	}), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(privateKeyFile, pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: privateKey,
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certificateFile, privateKeyFile
}

func TestNewTLSRelayServerRequiresCertificateKeyAndHandler(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	cert, key := writeTLSKeyPairForTest(t)
	tests := []struct {
		name        string
		address     string
		certificate string
		privateKey  string
		handler     http.Handler
	}{
		{name: "missing address", certificate: cert, privateKey: key, handler: handler},
		{name: "missing certificate", address: "127.0.0.1:8443", privateKey: key, handler: handler},
		{name: "missing private key", address: "127.0.0.1:8443", certificate: cert, handler: handler},
		{name: "missing handler", address: "127.0.0.1:8443", certificate: cert, privateKey: key},
		{name: "invalid address", address: "not-an-address", certificate: cert, privateKey: key, handler: handler},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewTLSRelayServer(test.address, test.certificate, test.privateKey, test.handler); err == nil {
				t.Fatal("NewTLSRelayServer() succeeded, want configuration error")
			}
		})
	}
}

func TestNewTLSRelayServerSetsSecureTimeoutsAndTLSMinimum(t *testing.T) {
	cert, key := writeTLSKeyPairForTest(t)
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	server, err := NewTLSRelayServer("127.0.0.1:8443", cert, key, handler)
	if err != nil {
		t.Fatalf("NewTLSRelayServer() error = %v", err)
	}
	if server.TLSConfig == nil || server.TLSConfig.MinVersion < 0x0303 || len(server.TLSConfig.Certificates) != 1 {
		t.Fatalf("unexpected TLS configuration: %+v", server.TLSConfig)
	}
	if server.ReadHeaderTimeout != RelayTLSReadHeaderTimeout ||
		server.ReadTimeout != RelayTLSReadTimeout ||
		server.WriteTimeout != RelayTLSWriteTimeout ||
		server.IdleTimeout != RelayTLSIdleTimeout ||
		server.MaxHeaderBytes != RelayTLSMaxHeaderBytes {
		t.Fatalf("unexpected HTTP server limits: %+v", server)
	}
}

func TestNewTLSRelayServerRejectsWeakPrivateKeyPermissionsOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows private key access is controlled with filesystem ACLs")
	}
	cert, key := writeTLSKeyPairForTest(t)
	if err := os.Chmod(key, 0o644); err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if _, err := NewTLSRelayServer("127.0.0.1:8443", cert, key, handler); err == nil {
		t.Fatal("NewTLSRelayServer() accepted a group/world-readable private key")
	}
}

func TestNewTLSRelayServerRejectsSymlinkedCertificateAndKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated Windows privileges")
	}
	cert, key := writeTLSKeyPairForTest(t)
	root := t.TempDir()
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

	certLink := filepath.Join(root, "certificate-link.pem")
	if err := os.Symlink(cert, certLink); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := NewTLSRelayServer("127.0.0.1:8443", certLink, key, handler); err == nil {
		t.Fatal("NewTLSRelayServer() accepted a symlinked certificate")
	}

	keyLink := filepath.Join(root, "private-key-link.pem")
	if err := os.Symlink(key, keyLink); err != nil {
		t.Skipf("private-key symlink unavailable: %v", err)
	}
	if _, err := NewTLSRelayServer("127.0.0.1:8443", cert, keyLink, handler); err == nil {
		t.Fatal("NewTLSRelayServer() accepted a symlinked private key")
	}
}
