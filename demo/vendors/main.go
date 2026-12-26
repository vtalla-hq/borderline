// Command vendors is one fake third-party service. It accepts anything, answers
// politely and keeps what it received so tests can read it back. Run one copy per
// vendor with VENDOR_NAME set. "vendors gencert <dir> <host>..." makes the CA and
// server certificate that the fake vendors share.
package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type record struct {
	Vendor string      `json:"vendor"`
	Proto  string      `json:"proto"`
	Time   time.Time   `json:"time"`
	Remote string      `json:"remote"`
	Method string      `json:"method,omitempty"`
	Host   string      `json:"host,omitempty"`
	Target string      `json:"target,omitempty"`
	Header http.Header `json:"header,omitempty"`
	Body   []byte      `json:"body"`
}

const (
	maxBody  = 1 << 20
	maxStore = 8 << 20 // keeps the process inside a small memory limit
)

type store struct {
	mu      sync.Mutex
	name    string
	records []record
	size    int
}

func (s *store) add(r record) {
	r.Vendor, r.Time = s.name, time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, r)
	s.size += len(r.Body) + 512
	for s.size > maxStore {
		s.size -= len(s.records[0].Body) + 512
		s.records = s.records[1:]
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	if len(os.Args) > 3 && os.Args[1] == "gencert" {
		if err := gencert(os.Args[2], os.Args[3:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	s := &store{name: env("VENDOR_NAME", "vendor"), records: []record{}}
	cert, err := tls.LoadX509KeyPair(env("TLS_CERT_FILE", "/certs/vendor.crt"), env("TLS_KEY_FILE", "/certs/vendor.key"))
	if err != nil {
		log.Fatal(err)
	}
	tlsConfig := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}

	plain := &http.Server{Handler: s.handler("http"), ReadHeaderTimeout: 5 * time.Second}
	secure := &http.Server{Handler: s.handler("https"), ReadHeaderTimeout: 5 * time.Second, TLSConfig: tlsConfig}
	control := &http.Server{Handler: s.control(), ReadHeaderTimeout: 5 * time.Second}
	go func() { log.Fatal(plain.Serve(listen("HTTP_ADDR", ":80"))) }()
	go func() { log.Fatal(secure.ServeTLS(listen("HTTPS_ADDR", ":443"), "", "")) }()
	go s.lines("tcp", listen("SYSLOG_ADDR", ":5514"))
	go s.lines("tls", tls.NewListener(listen("SYSLOG_TLS_ADDR", ":6514"), tlsConfig))
	go s.datagrams(env("STATSD_ADDR", ":8125"))
	log.Printf("vendor %s ready", s.name)
	log.Fatal(control.Serve(listen("CONTROL_ADDR", ":9900")))
}

func listen(name, fallback string) net.Listener {
	l, err := net.Listen("tcp", env(name, fallback))
	if err != nil {
		log.Fatal(err)
	}
	return l
}

func (s *store) handler(proto string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		s.add(record{Proto: proto, Remote: r.RemoteAddr, Method: r.Method, Host: r.Host, Target: r.RequestURI, Header: r.Header, Body: body})
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/chat/completions" {
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"Thanks, I am looking into that now."}}]}`)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		io.WriteString(w, `{"accepted":true}`)
	})
}

func (s *store) lines(proto string, l net.Listener) {
	for {
		conn, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			sc := bufio.NewScanner(conn)
			for sc.Scan() {
				s.add(record{Proto: proto, Remote: conn.RemoteAddr().String(), Body: append([]byte{}, sc.Bytes()...)})
			}
		}()
	}
}

func (s *store) datagrams(addr string) {
	conn, err := net.ListenPacket("udp", addr)
	if err != nil {
		log.Fatal(err)
	}
	buf := make([]byte, 64<<10)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			log.Fatal(err)
		}
		s.add(record{Proto: "udp", Remote: from.String(), Body: append([]byte{}, buf[:n]...)})
	}
}

func (s *store) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") })
	mux.HandleFunc("GET /records", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		out := append([]record{}, s.records...)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("DELETE /records", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.records, s.size = []record{}, 0
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func gencert(dir string, hosts []string) error {
	caFile := filepath.Join(dir, "vendor-ca.crt")
	if _, err := os.Stat(caFile); err == nil {
		return nil // keep the CA stable while services are running
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "Fake vendor test CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 3, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return err
	}
	// Reparse so the leaf gets an authority key ID, which Python 3.13+ insists on.
	if ca, err = x509.ParseCertificate(caDER); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano() + 1), Subject: pkix.Name{CommonName: hosts[0]}, DNSNames: hosts,
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(0, 3, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	// World readable because the vendors run as another user. It is a throwaway
	// key for fake hosts and the CA key is never written.
	for _, f := range []struct {
		name, kind string
		der        []byte
	}{
		{"vendor.key", "PRIVATE KEY", keyDER},
		{"vendor.crt", "CERTIFICATE", leafDER},
		{"vendor-ca.crt", "CERTIFICATE", caDER},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.name), pem.EncodeToMemory(&pem.Block{Type: f.kind, Bytes: f.der}), 0o644); err != nil {
			return err
		}
	}
	return nil
}
