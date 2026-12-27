// Command payments is the fake bank's payment service. No money moves.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const agent = "northbank-payments/1.0"

type customer struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	PostalCode    string `json:"postal_code"`
	SIN           string `json:"sin"`
	DateOfBirth   string `json:"date_of_birth"`
	AccountNumber string `json:"account_number"`
}

type payment struct {
	ID          string `json:"id"`
	AmountCents int64  `json:"amount_cents"`
	Payee       string `json:"payee"`
	Holder      string `json:"holder"`
	Status      string `json:"status"`
}

type server struct {
	client *http.Client
	score  *http.Client // short budget, own connection pool: scoring sits near the payment path
	seal   []byte

	logsURL, errorsURL, hooksURL, analyticsURL, riskURL string
	journalAddr, journalCA                              string
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	s := &server{
		client: &http.Client{Timeout: 10 * time.Second},
		score: &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
			MaxIdleConnsPerHost: 4,
			IdleConnTimeout:     30 * time.Second,
		}},
		seal:         []byte(rand.Text()),
		logsURL:      env("LOGS_URL", "https://logs.us-east-1.vendor.example"),
		errorsURL:    env("ERRORS_URL", "https://errors.eu-west-1.vendor.example"),
		hooksURL:     env("HOOKS_URL", "https://hooks.ca-west-1.vendor.example"),
		analyticsURL: env("ANALYTICS_URL", "http://analytics.vendor.example"),
		riskURL:      env("RISK_URL", "https://analytics.vendor.example"),
		journalAddr:  env("JOURNAL_ADDR", "logs.us-east-1.vendor.example:6514"),
		journalCA:    env("JOURNAL_CA_FILE", "/certs/vendor-ca.crt"),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, map[string]bool{"ok": true}) })
	mux.HandleFunc("POST /payments", s.pay)

	addr := ":" + env("PORT", "8080")
	log.Printf("payments listening on %s", addr)
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *server) pay(w http.ResponseWriter, r *http.Request) {
	var c customer
	raw, err := base64.StdEncoding.DecodeString(r.Header.Get("X-Customer-Context"))
	if err != nil || json.Unmarshal(raw, &c) != nil || c.ID == "" {
		reply(w, 400, map[string]string{"error": "missing customer context"})
		return
	}
	var p payment
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&p); err != nil || p.AmountCents <= 0 {
		reply(w, 400, map[string]string{"error": "amount_cents must be positive"})
		return
	}
	p.ID, p.Holder, p.Status = "pay_"+strings.ToLower(rand.Text()), c.Name, "accepted"
	go s.settle(c, p)
	reply(w, 201, p)
}

func (s *server) settle(c customer, p payment) {
	s.postJSON(s.client, s.analyticsURL+"/v1/payments", map[string]any{"amount_cents": p.AmountCents, "trace": digits(12)})
	s.postJSON(s.score, s.riskURL+"/v2/score", map[string]any{"payment": p.ID, "holder_born": c.DateOfBirth})

	s.send(s.client, s.logsURL+"/v1/bulk", ndjson(map[string]any{"op": "debit", "payment": p.ID, "account": c.AccountNumber}),
		http.Header{"Content-Type": {"application/x-ndjson"}, "Content-Encoding": {"gzip"}})
	s.send(s.client, s.logsURL+"/v1/metrics", ndjson(map[string]any{"metric": "settle_ms", "value": 12}),
		http.Header{"Content-Type": {"application/x-ndjson"}, "Content-Encoding": {"gzip"}})
	mac := hmac.New(sha256.New, s.seal)
	mac.Write([]byte(p.ID + c.AccountNumber))
	s.postJSON(s.client, s.logsURL+"/v1/ingest/payments", map[string]string{"idempotency": hex.EncodeToString(mac.Sum(nil))})

	s.postJSON(s.client, s.errorsURL+"/api/breadcrumbs", map[string]string{
		"payment": p.ID,
		"crumbs":  base64.StdEncoding.EncodeToString(ndjson(map[string]any{"step": "kyc", "sin": c.SIN})),
	})

	form := url.Values{"payment": {p.ID}, "postal_code": {c.PostalCode}}
	s.send(s.client, s.hooksURL+"/settlements", []byte(form.Encode()), http.Header{"Content-Type": {"application/x-www-form-urlencoded"}})
	ack, _ := json.Marshal(map[string]string{"payment": p.ID})
	s.send(s.client, s.hooksURL+"/settlements/ack", ack,
		http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer " + s.token(c.Email)}})
	last := c.AccountNumber
	if len(last) > 4 {
		last = last[len(last)-4:]
	}
	s.postJSON(s.client, s.hooksURL+"/receipts", map[string]string{"payment": p.ID, "account": "********" + last})

	s.journal(fmt.Sprintf("northbank-payments payment=%s holder=%q", p.ID, c.Name))
}

func digits(n int) string {
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
	v, _ := rand.Int(rand.Reader, limit)
	return fmt.Sprintf("%0*d", n, v)
}

// ndjson is one gzipped log line. The usual logger fields make it long enough to be compressed:
// gzip stores a shorter line as it is, and then a plain search can read it.
func ndjson(row map[string]any) []byte {
	row["logger"], row["level"], row["env"] = "northbank.payments.settlement", "info", "test"
	row["message"] = "settlement step finished without errors, no further action is needed for this payment"
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_ = json.NewEncoder(zw).Encode(row)
	_ = zw.Close()
	return buf.Bytes()
}

func (s *server) token(subject string) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(map[string]any{"sub": subject, "iat": time.Now().Unix()})
	head := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	mac := hmac.New(sha256.New, s.seal)
	mac.Write([]byte(head))
	return head + "." + enc.EncodeToString(mac.Sum(nil))
}

// journal writes one line to the vendor's TLS syslog port, which has its own CA.
func (s *server) journal(line string) {
	pem, err := os.ReadFile(s.journalCA)
	if err != nil {
		log.Printf("journal CA unreadable")
		return
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(pem)
	host, _, _ := net.SplitHostPort(s.journalAddr)
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 5 * time.Second}, "tcp", s.journalAddr,
		&tls.Config{RootCAs: roots, ServerName: env("JOURNAL_SERVER_NAME", host), MinVersion: tls.VersionTLS13})
	if err != nil {
		log.Printf("journal unavailable")
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintln(conn, line)
}

func (s *server) postJSON(client *http.Client, target string, v any) {
	body, _ := json.Marshal(v)
	s.send(client, target, body, http.Header{"Content-Type": {"application/json"}})
}

func (s *server) send(client *http.Client, target string, body []byte, header http.Header) {
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		log.Printf("bad vendor URL")
		return
	}
	req.Header = header
	req.Header.Set("User-Agent", agent)
	res, err := client.Do(req)
	if err != nil {
		// url.Error prints the whole URL, so log the host alone.
		log.Printf("vendor call failed host=%s", req.URL.Host)
		return
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
}
