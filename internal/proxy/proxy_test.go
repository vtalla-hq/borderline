package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

const (
	complete       = pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE
	truncated      = pb.CaptureOutcome_CAPTURE_OUTCOME_TRUNCATED
	notIntercepted = pb.UnreadableReason_UNREADABLE_REASON_TLS_NOT_INTERCEPTED
	notSupported   = pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL
)

type fakeSources string

func (s fakeSources) SourceByIP(context.Context, netip.Addr) (*pb.Source, bool) {
	return &pb.Source{Namespace: string(s), Workload: "web", Pod: "web-1"}, s != ""
}

type fixture struct {
	*Proxy
	addr      string
	collector *sensortest.Collector
	stop      context.CancelCauseFunc
	stopped   chan error
}

// launch starts a proxy that trusts the given vendors.
func launch(t testing.TB, sources Sources, vendors ...*httptest.Server) fixture {
	t.Helper()
	roots := x509.NewCertPool()
	for _, v := range vendors {
		roots.AddCert(v.Certificate())
	}
	return launchWith(t, sensortest.Start(t), sources, roots)
}

func launchWith(t testing.TB, c *sensortest.Collector, sources Sources, roots *x509.CertPool) fixture {
	t.Helper()
	p, err := New(sensortest.Pass(t, "bank"), Config{Link: c.Link(t, "bank", pb.SensorKind_SENSOR_KIND_PROXY), Sources: sources, UpstreamCAs: roots})
	if err != nil {
		t.Fatal(err)
	}
	p.sniffWait = 300 * time.Millisecond
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancelCause(context.Background())
	f := fixture{p, l.Addr().String(), c, stop, make(chan error, 1)}
	done := make(chan struct{})
	go func() { f.stopped <- p.Run(ctx, l); close(done) }()
	t.Cleanup(func() { stop(nil); <-done })
	for !p.ready.Load() {
		time.Sleep(time.Millisecond)
	}
	return f
}

func (f fixture) trust() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(f.CA())
	return pool
}

func (f fixture) client(t testing.TB, http2 bool) *http.Client {
	u, _ := url.Parse("http://" + f.addr)
	p := new(http.Protocols)
	p.SetHTTP1(!http2)
	p.SetHTTP2(http2)
	tr := &http.Transport{Proxy: http.ProxyURL(u), Protocols: p, DisableCompression: true,
		TLSClientConfig: &tls.Config{RootCAs: f.trust()}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

// dial opens a tunnel by hand.
func (f fixture) dial(t testing.TB, to string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_, _ = fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", to, to)
	r := bufio.NewReader(c)
	line, _ := r.ReadString('\n')
	if !strings.Contains(line, " 200 ") {
		t.Fatalf("CONNECT got %q", line)
	}
	_, _ = r.ReadString('\n')
	return c
}

func (f fixture) onlyUnreadable(t *testing.T, reason pb.UnreadableReason, detail string) *pb.ReportUnreadableRequest {
	t.Helper()
	got := sensortest.Wait(t, f.collector.Unreadable, 1)
	if len(got) != 1 || got[0].GetReason() != reason || !strings.Contains(got[0].GetDetail(), detail) {
		t.Fatalf("got %v, want one %v with %q", got, reason, detail)
	}
	return got[0]
}

// echo is a vendor that answers with what it got.
func echo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Got", r.Proto+" "+r.Method+" "+r.Host+r.RequestURI)
	w.Header().Set("Got-Forwarded", r.Header.Get("X-Forwarded-For"))
	b, _ := io.ReadAll(r.Body) // before answering, because Go's HTTP/1.1 server can't do both
	_, _ = w.Write(b)
}

func tlsVendor(t testing.TB, h http.HandlerFunc) *httptest.Server {
	s := httptest.NewUnstartedServer(h)
	s.EnableHTTP2 = true
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func TestNewNeedsAPass(t *testing.T) {
	if _, err := New(guard.Pass{}, Config{}); !errors.Is(err, guard.ErrRefused) {
		t.Errorf("got %v", err)
	}
}

func TestRequestsAreCapturedAndPassedOnUnchanged(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(echo))
	t.Cleanup(plain.Close)
	secure := tlsVendor(t, echo)
	f := launch(t, fakeSources("bank"), secure)
	for i, tt := range []struct {
		name    string
		vendor  *httptest.Server
		http2   bool
		chunked bool
		proto   string
	}{
		{"plain", plain, false, false, "HTTP/1.1"},
		{"plain chunked", plain, false, true, "HTTP/1.1"},
		{"TLS HTTP/1.1", secure, false, false, "HTTP/1.1"},
		{"TLS HTTP/1.1 chunked", secure, false, true, "HTTP/1.1"},
		{"TLS HTTP/2", secure, true, false, "HTTP/2.0"},
		{"TLS HTTP/2 without length", secure, true, true, "HTTP/2.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := bytes.Repeat([]byte("k1A 0B1 \x00\xff"), 20000)
			var r io.Reader = bytes.NewReader(body)
			if tt.chunked {
				r = io.MultiReader(r) // hides the length
			}
			// The semicolon and the odd escapes are things proxies like to tidy up.
			const path = "/a%2Fb/%7Ec?x=1;y=2&z=%zz"
			req, err := http.NewRequest("PUT", tt.vendor.URL, r)
			if err != nil {
				t.Fatal(err)
			}
			host := req.URL.Host
			req.URL.Opaque = "//" + host + path
			if tt.vendor == secure {
				req.URL.Opaque = path
			}
			req.Header["X-Two"] = []string{"one", "two"}
			req.Header.Set("Cookie", "id=4711")
			req.Header.Set("X-Forwarded-For", "192.0.2.1")
			req.Header.Set("Content-Encoding", "gzip") // not true, and must not matter
			resp, err := f.client(t, tt.http2).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			answer, err := io.ReadAll(resp.Body)
			if err != nil || !bytes.Equal(answer, body) {
				t.Errorf("the vendor got %d bytes, want %d (%v)", len(answer), len(body), err)
			}
			if got, want := resp.Header.Get("Got"), tt.proto+" PUT "+host+path; got != want {
				t.Errorf("the vendor got %q, want %q", got, want)
			}
			if got := resp.Header.Get("Got-Forwarded"); got != "192.0.2.1" {
				t.Errorf("X-Forwarded-For became %q", got)
			}

			c := sensortest.Wait(t, f.collector.Captures, i+1)[i]
			if !bytes.Equal(c.Body, body) || c.End.GetOutcome() != complete {
				t.Errorf("captured %d bytes, end %v", c.Size, c.End)
			}
			if got, want := string(c.Start.GetUrl()), strings.SplitAfter(tt.vendor.URL, "://")[0]+host+path; got != want {
				t.Errorf("url %q, want %q", got, want)
			}
			if !slices.Equal(c.Header("X-Two"), []string{"one", "two"}) || c.Header("Cookie") == nil || c.Header("Host")[0] != host {
				t.Errorf("headers %v", c.Start.GetHeaders())
			}
			if d := c.Start.GetDestination(); d.GetIp() != "127.0.0.1" || d.GetHost() != "" || d.GetPort() == 0 {
				t.Errorf("destination %v", d)
			}
			if c.Start.GetSource().GetWorkload() != "web" || c.Start.GetMethod() != "PUT" {
				t.Errorf("start %v", c.Start)
			}
		})
	}
	if u := f.collector.Unreadable(); len(u) != 0 {
		t.Errorf("unexpected unreadable traffic: %v", u)
	}
}

func TestHTTP2WithoutTLSInATunnel(t *testing.T) {
	v := httptest.NewUnstartedServer(http.HandlerFunc(echo))
	h2c := new(http.Protocols)
	h2c.SetUnencryptedHTTP2(true)
	v.Config.Protocols = h2c
	v.Start()
	t.Cleanup(v.Close)
	f := launch(t, fakeSources("bank"))
	tr := &http.Transport{Protocols: h2c, DialContext: func(_ context.Context, _, addr string) (net.Conn, error) { return f.dial(t, addr), nil }}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Post(v.URL+"/x", "text/plain", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Got"); !strings.HasPrefix(got, "HTTP/2.0 POST") {
		t.Errorf("the vendor got %q", got)
	}
	if c := sensortest.Wait(t, f.collector.Captures, 1)[0]; string(c.Body) != "hello" || c.End.GetOutcome() != complete {
		t.Errorf("captured %q, end %v", c.Body, c.End)
	}
}

// gRPC sends and receives at the same time on one request.
func TestHTTP2StreamsBothWays(t *testing.T) {
	v := tlsVendor(t, func(w http.ResponseWriter, r *http.Request) {
		s := bufio.NewScanner(r.Body)
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		for s.Scan() {
			_, _ = fmt.Fprintln(w, "re:", s.Text())
			_ = http.NewResponseController(w).Flush()
		}
		w.Header().Set(http.TrailerPrefix+"Grpc-Status", "0")
	})
	f := launch(t, fakeSources("bank"), v)
	body, write := io.Pipe()
	req, _ := http.NewRequestWithContext(t.Context(), "POST", v.URL, body)
	resp, err := f.client(t, true).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	answers := bufio.NewReader(resp.Body)
	for _, word := range []string{"one", "two"} {
		_, _ = fmt.Fprintln(write, word)
		if got, err := answers.ReadString('\n'); got != "re: "+word+"\n" {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	_ = write.Close()
	_, _ = io.Copy(io.Discard, answers)
	if resp.Trailer.Get("Grpc-Status") != "0" {
		t.Errorf("trailer lost: %v", resp.Trailer)
	}
	if c := sensortest.Wait(t, f.collector.Captures, 1)[0]; string(c.Body) != "one\ntwo\n" {
		t.Errorf("captured %q", c.Body)
	}
}

func TestDestinationNames(t *testing.T) {
	v := tlsVendor(t, echo)
	f := launch(t, fakeSources("bank"), v)
	_, port, _ := net.SplitHostPort(v.Listener.Addr().String())
	for i, tt := range []struct{ connect, want string }{
		{"127.0.0.1", "example.com"}, // only the TLS handshake names the vendor
		{"LocalHost.", "localhost"},
	} {
		c := tls.Client(f.dial(t, net.JoinHostPort(tt.connect, port)), &tls.Config{RootCAs: f.trust(), ServerName: "example.com"})
		_, _ = io.WriteString(c, "GET /p HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")
		if b, _ := io.ReadAll(c); !bytes.Contains(b, []byte("200 OK")) {
			t.Fatalf("%s: got %q", tt.connect, b)
		}
		got := sensortest.Wait(t, f.collector.Captures, i+1)[i].Start
		if d := got.GetDestination(); d.GetHost() != tt.want || d.GetIp() != "127.0.0.1" {
			t.Errorf("%s: destination %v, want host %s", tt.connect, d, tt.want)
		}
		if string(got.GetUrl()) != "https://example.com/p" {
			t.Errorf("url %s", got.GetUrl())
		}
	}
}

func TestPinnedCertificateIsUnreadable(t *testing.T) {
	var reached atomic.Bool
	v := tlsVendor(t, func(http.ResponseWriter, *http.Request) { reached.Store(true) })
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		t.Run(tls.VersionName(version), func(t *testing.T) {
			f := launch(t, fakeSources("bank"), v)
			pinned := x509.NewCertPool()
			pinned.AddCert(v.Certificate())
			c := tls.Client(f.dial(t, v.Listener.Addr().String()), &tls.Config{RootCAs: pinned, ServerName: "example.com", MaxVersion: version})
			if err := c.Handshake(); err == nil {
				t.Fatal("the pinned client accepted the test certificate")
			}
			f.onlyUnreadable(t, notIntercepted, "did not accept the test certificate")
		})
	}
	if reached.Load() {
		t.Error("the vendor got a request")
	}
}

// Some apps complete the handshake, compare the certificate themselves and hang up.
func TestPinningInsideTheAppIsUnreadable(t *testing.T) {
	v := tlsVendor(t, echo)
	f := launch(t, fakeSources("bank"), v)
	c := tls.Client(f.dial(t, v.Listener.Addr().String()), &tls.Config{RootCAs: f.trust(), ServerName: "example.com"})
	if err := c.Handshake(); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	f.onlyUnreadable(t, notIntercepted, "right after the handshake")
}

// lineVendor answers each line. If greeting is set it speaks before the client does.
func lineVendor(t *testing.T, l net.Listener, greeting string) string {
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = io.WriteString(c, greeting)
				s := bufio.NewScanner(c)
				for s.Scan() {
					_, _ = fmt.Fprintf(c, "ok %s\n", s.Text())
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestOtherProtocolsPassAndAreReported(t *testing.T) {
	v := tlsVendor(t, echo) // only for its certificate
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	tests := []struct {
		name, greeting, detail string
		tls                    bool
	}{
		{"syslog", "", "not HTTP or TLS", false},
		{"server speaks before the client", "220 hi\n", "waited for the server", false},
		{"syslog in TLS", "", "TLS was decrypted, but inside", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := launch(t, fakeSources("bank"), v)
			l := listen()
			if tt.tls {
				l = tls.NewListener(l, &tls.Config{Certificates: v.TLS.Certificates})
			}
			c := f.dial(t, lineVendor(t, l, tt.greeting))
			if tt.tls {
				c = tls.Client(c, &tls.Config{RootCAs: f.trust(), ServerName: "example.com"})
			}
			r := bufio.NewReader(c)
			if tt.greeting != "" {
				if got, _ := r.ReadString('\n'); got != tt.greeting {
					t.Fatalf("greeting %q", got)
				}
			}
			_, _ = io.WriteString(c, "<34>login k1A\n")
			if got, _ := r.ReadString('\n'); got != "ok <34>login k1A\n" {
				t.Fatalf("got %q", got)
			}
			if u := f.onlyUnreadable(t, notSupported, tt.detail); u.GetDestination().GetIp() != "127.0.0.1" {
				t.Errorf("destination %v", u.GetDestination())
			}
			if n := len(f.collector.Captures()); n != 0 {
				t.Errorf("%d captures of something that isn't HTTP", n)
			}
		})
	}
}

func TestBrokenHTTPIsReported(t *testing.T) {
	v := httptest.NewServer(http.HandlerFunc(echo))
	t.Cleanup(v.Close)
	for _, tt := range []struct {
		name, send string
		captures   int
	}{
		{"at once", "GET / NOTHTTP\r\n\r\n", 0},
		{"after a good request", "GET / HTTP/1.1\r\nHost: a\r\n\r\nGET / NOTHTTP\r\n\r\n", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := launch(t, fakeSources("bank"))
			c := f.dial(t, v.Listener.Addr().String())
			_, _ = io.WriteString(c, tt.send)
			_, _ = io.Copy(io.Discard, c)
			f.onlyUnreadable(t, notSupported, "not valid")
			// Captures and unreadable items arrive separately, in any order.
			if n := len(sensortest.Wait(t, f.collector.Captures, tt.captures)); n != tt.captures {
				t.Errorf("%d captures, want %d", n, tt.captures)
			}
		})
	}
}

func TestUpgradedConnectionIsReported(t *testing.T) {
	v := tlsVendor(t, func(w http.ResponseWriter, _ *http.Request) {
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		line, _ := rw.ReadString('\n')
		_, _ = io.WriteString(c, "ok "+line)
	})
	f := launch(t, fakeSources("bank"), v)
	c := tls.Client(f.dial(t, v.Listener.Addr().String()), &tls.Config{RootCAs: f.trust(), ServerName: "example.com"})
	_, _ = io.WriteString(c, "GET /chat HTTP/1.1\r\nHost: example.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != 101 {
		t.Fatalf("got %v, %v", resp, err)
	}
	_ = resp.Body.Close()
	_, _ = io.WriteString(c, "hello\n")
	if got, _ := r.ReadString('\n'); got != "ok hello\n" {
		t.Errorf("got %q", got)
	}
	f.onlyUnreadable(t, notSupported, "websocket")
	if c := sensortest.Wait(t, f.collector.Captures, 1)[0]; !strings.HasSuffix(string(c.Start.GetUrl()), "/chat") {
		t.Errorf("url %s", c.Start.GetUrl())
	}
}

func TestIncompleteBodiesAreTruncated(t *testing.T) {
	v := httptest.NewServer(http.HandlerFunc(echo))
	t.Cleanup(v.Close)
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = gone.Close()
	for _, tt := range []struct{ name, to, send, detail string }{
		{"app hangs up", v.Listener.Addr().String(), "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 100\r\n\r\npart", "stopped sending"},
		{"vendor is down", gone.Addr().String(), "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 4\r\n\r\npart", "could not deliver"},
		{"trailing headers", v.Listener.Addr().String(), "POST / HTTP/1.1\r\nHost: a\r\nTrailer: X-T\r\nTransfer-Encoding: chunked\r\n\r\n4\r\npart\r\n0\r\nX-T: k1A\r\n\r\n", "trailing headers"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := launch(t, fakeSources("bank"))
			c := f.dial(t, tt.to)
			_, _ = io.WriteString(c, tt.send)
			time.Sleep(50 * time.Millisecond)
			_ = c.(*net.TCPConn).CloseWrite()
			_, _ = io.Copy(io.Discard, c)
			got := sensortest.Wait(t, f.collector.Captures, 1)[0]
			if got.End.GetOutcome() != truncated || !strings.Contains(got.End.GetDetail(), tt.detail) {
				t.Errorf("end %v, want truncated with %q", got.End, tt.detail)
			}
		})
	}
}

func TestOnlyTheTestNamespaceIsServed(t *testing.T) {
	var reached atomic.Bool
	v := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	t.Cleanup(v.Close)
	for _, from := range []fakeSources{"", "production"} {
		f := launch(t, from)
		resp, err := f.client(t, false).Get(v.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		c, err := net.Dial("tcp", f.addr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(c, "CONNECT a.example:443 HTTP/1.1\r\nHost: a.example:443\r\n\r\n")
		tunnel, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = tunnel.Body.Close()
		_ = c.Close()
		if resp.StatusCode != http.StatusForbidden || tunnel.StatusCode != http.StatusForbidden {
			t.Errorf("source %q got %d and %d, want 403", from, resp.StatusCode, tunnel.StatusCode)
		}
		if len(f.collector.Captures())+len(f.collector.Unreadable()) != 0 {
			t.Error("recorded traffic from another namespace")
		}
	}
	if reached.Load() {
		t.Error("the vendor got a request")
	}
}

func TestWaitsForTheCollector(t *testing.T) {
	c := sensortest.Start(t)
	p, err := New(sensortest.Pass(t, "bank"), Config{Link: c.Link(t, "bank", pb.SensorKind_SENSOR_KIND_PROXY), Sources: fakeSources("bank")})
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(p) // the handler alone: nobody has registered
	defer s.Close()
	u, _ := url.Parse(s.URL)
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}}).Get("http://a.example/")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("got %d, want 503", resp.StatusCode)
	}
	resp, err = http.Get(s.URL + "/ca.crt")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !bytes.Equal(got, p.CA()) || bytes.Contains(got, []byte("PRIVATE")) {
		t.Errorf("/ca.crt gave %q", got)
	}
}

func TestStopsAtOnceWhenTheLabelIsRemoved(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := launch(t, fakeSources("bank"))
	c := f.dial(t, lineVendor(t, l, ""))
	_, _ = io.WriteString(c, "<1>\n")
	if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	f.stop(fmt.Errorf("%w: label removed", guard.ErrRefused))
	select {
	case err := <-f.stopped:
		if !errors.Is(err, guard.ErrRefused) {
			t.Errorf("got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("still running")
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Error("the open tunnel survived")
	}
}

func TestCertificates(t *testing.T) {
	a, err := newAuthority("bank")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newAuthority("bank")
	if bytes.Equal(a.pem, b.pem) {
		t.Error("two runs share a CA")
	}
	if life := time.Until(a.cert.NotAfter); life > 24*time.Hour {
		t.Errorf("the CA lives %v", life)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(a.pem)
	for _, host := range []string{"a.example", "192.0.2.1", "2001:db8::1"} {
		c, err := a.issue(host)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(c.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool}); err != nil {
			t.Errorf("%s: %v", host, err)
		}
		if len(leaf.AuthorityKeyId) == 0 { // Python 3.13 insists on it
			t.Errorf("%s: no authority key ID", host)
		}
	}
	for i := range maxCerts + 10 {
		if _, err := a.issue(fmt.Sprintf("h%d.example", i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.issued) > maxCerts {
		t.Errorf("%d certificates kept", len(a.issued))
	}
}

// pattern produces n bytes without holding them.
type pattern struct{ n int64 }

func (p *pattern) Read(b []byte) (int, error) {
	if p.n == 0 {
		return 0, io.EOF
	}
	b = b[:min(int64(len(b)), p.n)]
	for i := range b {
		b[i] = byte(i)
	}
	p.n -= int64(len(b))
	return len(b), nil
}

// The app, the vendor and the collector run in this process too, so the limit covers all.
func TestLargeBodyNeedsLittleMemory(t *testing.T) {
	const size, limit = 256 << 20, 48 << 20
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%v", http2), func(t *testing.T) {
			var received int64
			v := tlsVendor(t, func(_ http.ResponseWriter, r *http.Request) {
				h := sha256.New()
				received, _ = io.Copy(h, r.Body)
			})
			f := launch(t, fakeSources("bank"), v)
			runtime.GC()
			var before runtime.MemStats
			runtime.ReadMemStats(&before)
			var peak atomic.Uint64
			done := make(chan struct{})
			watching := make(chan struct{})
			go func() {
				defer close(watching)
				for {
					var m runtime.MemStats
					runtime.ReadMemStats(&m)
					peak.Store(max(peak.Load(), m.HeapAlloc))
					select {
					case <-done:
						return
					case <-time.After(5 * time.Millisecond):
					}
				}
			}()
			resp, err := f.client(t, http2).Post(v.URL, "application/octet-stream", &pattern{size})
			close(done)
			<-watching
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			c := sensortest.Wait(t, f.collector.Captures, 1)[0]
			if received != size || c.Size != size || c.End.GetOutcome() != complete {
				t.Errorf("vendor got %d, collector %d (%v), want %d", received, c.Size, c.End, size)
			}
			grown := int64(peak.Load()) - int64(before.HeapAlloc)
			t.Logf("heap grew by at most %d MiB for a %d MiB body", grown>>20, size>>20)
			if grown > limit {
				t.Errorf("heap grew by %d MiB, limit %d", grown>>20, limit>>20)
			}
		})
	}
}

// A hung collector must cost completeness, not memory and not the app's request.
func TestHungCollectorDoesNotBlockTheApp(t *testing.T) {
	var received int64
	v := tlsVendor(t, func(_ http.ResponseWriter, r *http.Request) { received, _ = io.Copy(io.Discard, r.Body) })
	f := launch(t, fakeSources("bank"), v)
	f.Link.Stall = 200 * time.Millisecond
	f.collector.Freeze()
	resp, err := f.client(t, false).Post(v.URL, "application/octet-stream", &pattern{32 << 20})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if received != 32<<20 {
		t.Errorf("the vendor got %d bytes", received)
	}
	f.collector.Thaw()
	if c := sensortest.Wait(t, f.collector.Captures, 1)[0]; c.End.GetOutcome() != truncated || c.Size >= 32<<20 {
		t.Errorf("captured %d bytes, end %v", c.Size, c.End)
	}
}

func FuzzGuess(f *testing.F) {
	for _, s := range []string{"GET / HTTP/1.1\r\n", "PRI * HTTP/2.0", "\x16\x03\x01", "<34>x", "PO", ""} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		// More bytes may settle an undecided guess but never change a settled one.
		settled := undecided
		for i := range len(b) + 1 {
			k := guess(b[:i], true)
			if settled != undecided && k != settled {
				t.Fatalf("%q: %v became %v", b[:i], settled, k)
			}
			settled = k
		}
	})
}
