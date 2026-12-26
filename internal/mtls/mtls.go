// Package mtls builds the mutual TLS settings used between the sensors and the collector.
// Captured requests are sent over this link after decryption, so it must never be plaintext
// outside one machine.
package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// Files are PEM file paths. CA is what the other side's certificate must be signed by.
type Files struct{ CA, Cert, Key string }

// Server returns credentials for a collector listening on addr.
func Server(addr string, f Files) (credentials.TransportCredentials, error) {
	cfg, err := config(addr, f)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return insecure.NewCredentials(), nil
	}
	cfg.ClientAuth = tls.RequireAndVerifyClientCert
	cfg.ClientCAs = cfg.RootCAs
	return credentials.NewTLS(cfg), nil
}

// Client returns credentials for a sensor connecting to addr.
func Client(addr string, f Files) (credentials.TransportCredentials, error) {
	cfg, err := config(addr, f)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return insecure.NewCredentials(), nil
	}
	return credentials.NewTLS(cfg), nil
}

// config returns nil settings and no error only for a loopback address without files.
func config(addr string, f Files) (*tls.Config, error) {
	if f == (Files{}) {
		if loopback(addr) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s is not a loopback address, so mutual TLS files are required", addr)
	}
	if f.CA == "" || f.Cert == "" || f.Key == "" {
		return nil, errors.New("mutual TLS needs a CA, a certificate and a key")
	}
	cert, err := tls.LoadX509KeyPair(f.Cert, f.Key)
	if err != nil {
		return nil, err
	}
	pem, err := os.ReadFile(f.CA)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("no certificate in %s", f.CA)
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}, RootCAs: pool}, nil
}

func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
