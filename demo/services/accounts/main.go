// Command accounts is the fake bank's customer record service. Records live in
// memory, so a restart empties the bank.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

const agent = "northbank-accounts/1.0"

type Customer struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	Phone         string `json:"phone"`
	PostalCode    string `json:"postal_code"`
	SIN           string `json:"sin"`
	Address       string `json:"address"`
	DateOfBirth   string `json:"date_of_birth"`
	AccountNumber string `json:"account_number"`
	Note          string `json:"note"`
}

type server struct {
	mu        sync.RWMutex
	customers map[string]Customer

	client      *http.Client
	logsURL     string
	errorsURL   string
	hooksURL    string
	syslogAddr  string
	metricsAddr string
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	s := &server{
		customers: map[string]Customer{},
		// The default transport already follows the proxy variables and SSL_CERT_FILE.
		client:      &http.Client{Timeout: 10 * time.Second},
		logsURL:     env("LOGS_URL", "https://logs.us-east-1.vendor.example"),
		errorsURL:   env("ERRORS_URL", "https://errors.eu-west-1.vendor.example"),
		hooksURL:    env("HOOKS_URL", "https://hooks.ap-southeast-2.vendor.example"),
		syslogAddr:  env("SYSLOG_ADDR", "logs.us-east-1.vendor.example:5514"),
		metricsAddr: env("METRICS_ADDR", "analytics.vendor.example:8125"),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("POST /customers", s.create)
	mux.HandleFunc("GET /customers/{id}", s.get)
	mux.HandleFunc("GET /search", s.search)

	addr := ":" + env("PORT", "8080")
	log.Printf("accounts listening on %s", addr)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var c Customer
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&c); err != nil {
		reply(w, 400, map[string]string{"error": "invalid JSON"})
		return
	}
	for name, v := range map[string]string{"name": c.Name, "email": c.Email, "phone": c.Phone, "postal_code": c.PostalCode,
		"sin": c.SIN, "address": c.Address, "date_of_birth": c.DateOfBirth, "account_number": c.AccountNumber} {
		if strings.TrimSpace(v) == "" {
			reply(w, 400, map[string]string{"error": "missing " + name})
			return
		}
	}
	c.ID = "cus_" + strings.ToLower(rand.Text())
	s.mu.Lock()
	s.customers[c.ID] = c
	s.mu.Unlock()
	go s.opened(c)
	reply(w, 201, c)
}

func (s *server) get(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	c, ok := s.customers[r.PathValue("id")]
	s.mu.RUnlock()
	if !ok {
		reply(w, 404, map[string]string{"error": "no such customer"})
		return
	}
	reply(w, 200, c)
}

func (s *server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(r.URL.Query().Get("q"))
	ids := []string{}
	s.mu.RLock()
	for id, c := range s.customers {
		if q != "" && (strings.Contains(strings.ToLower(c.Name), q) || strings.Contains(c.Phone, q)) {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	reply(w, 200, map[string][]string{"ids": ids})
}

func (s *server) opened(c Customer) {
	s.syslog(fmt.Sprintf("<134>1 %s accounts northbank-accounts - - - account opened user=%s",
		time.Now().UTC().Format(time.RFC3339), c.Email))
	s.count("accounts.opened", "region:"+strings.ReplaceAll(c.PostalCode, " ", ""))
	s.post(s.logsURL+"/v1/ingest/accounts", map[string]string{"msg": "record created", "ref": c.ID})
	s.post(s.hooksURL+"/notices", map[string]string{"template": "welcome", "callback": "1-800-555-0199"})
	s.post(s.errorsURL+"/api/events", map[string]string{
		"message": fmt.Sprintf("geocoder miss: postal code rejected (length %d)", len(c.PostalCode)),
		"stack":   string(debug.Stack()),
	})
}

func (s *server) syslog(line string) {
	conn, err := net.DialTimeout("tcp", s.syslogAddr, 5*time.Second)
	if err != nil {
		log.Printf("syslog unavailable")
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintln(conn, line)
}

func (s *server) count(name, tag string) {
	conn, err := net.Dial("udp", s.metricsAddr)
	if err != nil {
		log.Printf("metrics unavailable")
		return
	}
	defer conn.Close()
	fmt.Fprintf(conn, "northbank-%s:1|c|#%s", name, tag)
}

func (s *server) post(target string, v any) {
	body, _ := json.Marshal(v)
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		log.Printf("bad vendor URL")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", agent)
	res, err := s.client.Do(req)
	if err != nil {
		// url.Error prints the whole URL, so log the host alone.
		u, _ := url.Parse(target)
		log.Printf("vendor call failed host=%s", u.Host)
		return
	}
	res.Body.Close()
}
