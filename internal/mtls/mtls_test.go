package mtls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPlaintextOnlyOnLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:7443": true, "[::1]:7443": true, "localhost:7443": true,
		"0.0.0.0:7443": false, ":7443": false, "collector:7443": false, "10.0.0.1:7443": false, "127.0.0.1": false,
	} {
		for side, build := range map[string]func() error{
			"server": func() error { _, err := Server(addr, Files{}); return err },
			"client": func() error { _, err := Client(addr, Files{}); return err },
		} {
			if err := build(); (err == nil) != ok {
				t.Errorf("%s on %q: %v", side, addr, err)
			}
		}
	}
	if _, err := Server("127.0.0.1:1", Files{CA: "ca.pem"}); err == nil {
		t.Error("half a set of files was accepted")
	}
}

// issue writes a new CA and a certificate signed by it.
func issue(t *testing.T) Files {
	t.Helper()
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	must := func(b []byte, err error) []byte {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	return Files{
		CA:   write("ca.pem", "CERTIFICATE", must(x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey))),
		Cert: write("cert.pem", "CERTIFICATE", must(x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey))),
		Key:  write("key.pem", "PRIVATE KEY", must(x509.MarshalPKCS8PrivateKey(key))),
	}
}

func handshake(t *testing.T, server, client Files) error {
	t.Helper()
	const addr = "127.0.0.1:7443"
	s, err := Server(addr, server)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Client(addr, client)
	if err != nil {
		t.Fatal(err)
	}
	// Both creds enforce TLS; drive them over a real socket.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	done := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _, err = s.ServerHandshake(conn)
			_ = conn.Close()
		}
		done <- err
	}()
	conn, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _, clientErr := c.ClientHandshake(t.Context(), "127.0.0.1", conn)
	if clientErr != nil {
		_ = conn.Close()
	}
	if serverErr := <-done; serverErr != nil {
		return serverErr
	}
	return clientErr
}

func TestMutualTLS(t *testing.T) {
	good, other := issue(t), issue(t)
	if err := handshake(t, good, good); err != nil {
		t.Errorf("matching certificates: %v", err)
	}
	stranger := Files{CA: good.CA, Cert: other.Cert, Key: other.Key}
	if handshake(t, good, stranger) == nil {
		t.Error("the collector accepted a sensor signed by another CA")
	}
	if handshake(t, stranger, good) == nil {
		t.Error("the sensor accepted a collector signed by another CA")
	}
}
