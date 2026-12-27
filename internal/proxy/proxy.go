// Package proxy is the egress proxy of a Borderline test. The test app sends its outgoing
// traffic here (HTTP_PROXY and HTTPS_PROXY); the proxy decrypts it with a certificate
// authority the app was told to trust, copies every request to the collector while
// passing it on, and reports whatever it could not read.
//
// It works only for pods of a namespace that passed the safety guard.
//
// Limits:
//   - It reads HTTP/1.1 and HTTP/2, plain or in TLS. HTTP/3 uses UDP and never comes here.
//   - An app that pins its vendor's certificate can't connect through the proxy.
//   - Vendors that ask the app for a client certificate refuse the proxy.
//   - Pods on the host network can't be told apart from the node, so they are refused.
//   - Headers are reported sorted by name, because Go's server doesn't keep their order.
package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/netutil"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
)

const (
	maxConnections = 2048
	idleTimeout    = 2 * time.Minute
)

// Sources finds the pod behind an address. It must know pods of the guarded namespace only.
type Sources interface {
	SourceByIP(ctx context.Context, ip netip.Addr) (*pb.Source, bool)
}

// Config is what New needs.
type Config struct {
	Link    *sensor.Link
	Sources Sources
	// UpstreamCAs verifies the vendors' certificates. Nil means the system's.
	UpstreamCAs *x509.CertPool
}

// Proxy is one egress proxy with its own certificate authority.
type Proxy struct {
	Config
	pass   guard.Pass
	ca     *authority
	dialer net.Dialer
	plain  *http.Transport
	server *http.Server
	tunnel tunnelListener
	ready  atomic.Bool

	// sniffWait is how long a silent app may take before the connection counts as one
	// where the server speaks before the client, which HTTP never does.
	sniffWait time.Duration
}

// New creates the proxy and its certificate authority. It opens no socket.
func New(pass guard.Pass, c Config) (*Proxy, error) {
	if !pass.Valid() {
		return nil, fmt.Errorf("%w: the proxy needs a valid pass", guard.ErrRefused)
	}
	ca, err := newAuthority(pass.Namespace())
	if err != nil {
		return nil, err
	}
	p := &Proxy{Config: c, pass: pass, ca: ca, dialer: net.Dialer{Timeout: 10 * time.Second},
		tunnel: tunnelListener{conns: make(chan net.Conn), done: make(chan struct{})}, sniffWait: 3 * time.Second}
	p.plain = p.transport(nil, new(http.Protocols))
	p.plain.Protocols.SetHTTP1(true)
	p.plain.Protocols.SetHTTP2(true)

	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true) // the tunnels are decrypted before they get to the server
	p.server = &http.Server{
		Handler: p, Protocols: protocols, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: idleTimeout,
		HTTP2:    &http.HTTP2Config{MaxReceiveBufferPerStream: 256 << 10, MaxReceiveBufferPerConnection: 1 << 20},
		ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if t, ok := c.(*tunnel); ok {
				return context.WithValue(ctx, tunnelKey{}, t)
			}
			return ctx
		},
		ConnState: func(c net.Conn, s http.ConnState) {
			if t, ok := c.(*tunnel); ok {
				p.tunnelState(t, s)
			}
		},
	}
	return p, nil
}

// CA is the certificate, in PEM form, that the test app must trust.
func (p *Proxy) CA() []byte { return slices.Clone(p.ca.pem) }

// Run serves until ctx ends. Before the collector has answered it only hands out the CA
// certificate and refuses everything else, so nothing passes unseen.
func (p *Proxy) Run(ctx context.Context, l net.Listener) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	serve := func(l net.Listener) {
		wg.Go(func() {
			if err := p.server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				stop(err)
			}
		})
	}
	serve(netutil.LimitListener(l, maxConnections))
	serve(&p.tunnel)
	expired := time.AfterFunc(time.Until(p.ca.cert.NotAfter), func() {
		stop(errors.New("the run's certificate authority has expired; restart the proxy and trust the new one"))
	})
	defer expired.Stop()

	if err := p.Link.Register(ctx); err != nil && ctx.Err() == nil {
		stop(err)
	}
	if ctx.Err() == nil {
		p.ready.Store(true)
		p.Link.Heartbeat(ctx)
	}

	cause := context.Cause(ctx)
	p.ready.Store(false)
	if !errors.Is(cause, guard.ErrRefused) {
		// Let requests that are under way finish. Without the test label, stop at once.
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = p.server.Shutdown(end)
		cancel()
	}
	_ = p.server.Close()
	p.tunnel.closeAll()
	wg.Wait()
	p.plain.CloseIdleConnections()
	return cause
}

func (p *Proxy) transport(t *tls.Config, protocols *http.Protocols) *http.Transport {
	if t == nil {
		t = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamCAs}
	}
	return &http.Transport{
		DialContext: p.dialer.DialContext, TLSClientConfig: t, TLSHandshakeTimeout: 10 * time.Second,
		Protocols: protocols, DisableCompression: true, // bodies must pass unchanged
		MaxIdleConns: 100, MaxIdleConnsPerHost: 16, IdleConnTimeout: 30 * time.Second,
	}
}

// ServeHTTP handles requests to the proxy and, after decryption, those inside tunnels.
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t, inside := r.Context().Value(tunnelKey{}).(*tunnel)
	if inside {
		t.handled.Store(true)
		t.answering.Store(true)
		if r.Method == http.MethodConnect {
			p.Link.Unreadable(t.source, t.destination(""), pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL,
				"a tunnel inside a tunnel was refused")
			http.Error(w, "nested tunnels are not supported", http.StatusNotImplemented)
			return
		}
		p.forward(w, r, target{scheme: t.scheme, authority: t.authority, transport: t.transport, destination: t.destination, source: t.source})
		return
	}

	if r.Method != http.MethodConnect && !r.URL.IsAbs() {
		p.own(w, r)
		return
	}
	if !p.ready.Load() {
		http.Error(w, "the Borderline proxy is waiting for a test run", http.StatusServiceUnavailable)
		return
	}
	source, ok := p.source(r)
	if !ok {
		slog.Warn("refused traffic from outside the guarded namespace", "from", r.RemoteAddr)
		http.Error(w, "this proxy only serves pods of its test namespace", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodConnect {
		p.connect(w, r, source)
		return
	}
	defaults := map[string]string{"http": "80", "https": "443"}
	port, ok := defaults[r.URL.Scheme]
	if !ok || r.URL.Hostname() == "" {
		http.Error(w, "unsupported URL", http.StatusBadRequest)
		return
	}
	if r.URL.Port() != "" {
		port = r.URL.Port()
	}
	dest, err := destination(net.JoinHostPort(r.URL.Hostname(), port))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p.forward(w, r, target{scheme: r.URL.Scheme, authority: r.URL.Host, transport: p.plain, destination: dest, source: source})
}

// own answers requests meant for the proxy itself.
func (p *Proxy) own(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/ca.crt":
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(p.ca.pem)
	case "/healthz":
		_, _ = w.Write([]byte("ok\n"))
	default:
		http.NotFound(w, r)
	}
}

func (p *Proxy) source(r *http.Request) (*pb.Source, bool) {
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return nil, false
	}
	s, ok := p.Sources.SourceByIP(r.Context(), from.Addr().Unmap())
	return s, ok && p.pass.Allows(s.GetNamespace())
}

// target says where a request goes.
type target struct {
	scheme, authority string
	transport         http.RoundTripper
	destination       func(ip string) *pb.Destination
	source            *pb.Source
}

// destination parses host:port. The result adds the address that was connected to.
func destination(authority string) (func(ip string) *pb.Destination, error) {
	host, portText, err := net.SplitHostPort(authority)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 || host == "" {
		return nil, fmt.Errorf("bad destination %q", authority)
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	literal := ""
	if a, err := netip.ParseAddr(host); err == nil {
		host, literal = "", a.Unmap().WithZone("").String()
	}
	return func(ip string) *pb.Destination {
		if ip == "" {
			ip = literal
		}
		return &pb.Destination{Host: host, Ip: ip, Port: uint32(port)} //nolint:gosec // parsed as 16 bits
	}, nil
}

// forward passes one request on and copies it to the collector while it is being sent.
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, to target) {
	e := &exchange{link: p.Link, request: r, body: r.Body, target: to}
	// Some servers answer before they have the whole request, and gRPC streams both ways.
	_ = http.NewResponseController(w).EnableFullDuplex()

	ctx := httptrace.WithClientTrace(r.Context(), &httptrace.ClientTrace{
		GotConn: func(i httptrace.GotConnInfo) { e.begin(remoteIP(i.Conn)) },
	})
	in := r.WithContext(ctx)
	if r.ContentLength != 0 {
		in.Body = e
	}
	failure := "the destination answered or hung up before the whole request was sent"
	defer func() {
		// The request never reached a connection if this begins it. What the app tried to
		// send still counts.
		e.begin("")
		e.end(failure)
	}()
	(&httputil.ReverseProxy{
		Transport: to.transport, FlushInterval: -1, ErrorLog: p.server.ErrorLog,
		Rewrite: func(pr *httputil.ProxyRequest) {
			// ReverseProxy tidies the query and drops these headers. The vendor must get
			// what the app sent.
			u := *r.URL
			u.Scheme, u.Host = to.scheme, to.authority
			pr.Out.URL, pr.Out.Host = &u, r.Host
			for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if v, ok := r.Header[h]; ok {
					pr.Out.Header[h] = v
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusSwitchingProtocols {
				p.Link.Unreadable(to.source, e.destination(), pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL,
					"the connection switched to "+resp.Header.Get("Upgrade")+", whose messages are not read")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			failure = "the proxy could not deliver the request: " + err.Error()
			w.WriteHeader(http.StatusBadGateway)
		},
	}).ServeHTTP(w, in)
}

func remoteIP(c net.Conn) string {
	if a, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil {
		return a.Addr().Unmap().WithZone("").String()
	}
	return ""
}

// exchange is one request on its way out. It stands in for the request body, so every
// byte the vendor gets is copied to the collector as it is read. Nothing is kept.
type exchange struct {
	link    *sensor.Link
	request *http.Request
	body    io.ReadCloser
	target  target

	mu      sync.Mutex
	dest    *pb.Destination
	capture *sensor.Capture
}

// begin starts the capture once a connection exists, because the report needs its address.
func (e *exchange) begin(ip string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.capture != nil {
		return
	}
	e.dest = e.target.destination(ip)
	e.capture = e.link.Capture(&pb.CaptureStart{
		Source: e.target.source, Destination: e.dest, Method: e.request.Method,
		Url: rawURL(e.request, e.target.scheme), Headers: headers(e.request),
	})
	if e.request.ContentLength == 0 {
		e.capture.End("")
	}
}

func (e *exchange) destination() *pb.Destination {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dest
}

func (e *exchange) end(detail string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.capture.End(detail)
}

func (e *exchange) Read(b []byte) (int, error) {
	n, err := e.body.Read(b[:min(len(b), sensor.MaxFrame)]) // one frame, not one and a bit
	e.begin("")
	e.mu.Lock()
	e.capture.Write(b[:n])
	e.mu.Unlock()
	switch {
	case err == nil:
	case !errors.Is(err, io.EOF):
		e.end("the app stopped sending: " + err.Error())
	case len(e.request.Trailer) > 0:
		e.end("the request had trailing headers, which are not searched")
	default:
		e.end("")
	}
	return n, err
}

func (e *exchange) Close() error { return e.body.Close() }

// rawURL is the absolute URL with the path and query exactly as sent.
func rawURL(r *http.Request, scheme string) []byte {
	if u, err := url.Parse(r.RequestURI); err == nil && u.IsAbs() {
		return []byte(r.RequestURI)
	}
	return []byte(scheme + "://" + r.Host + r.RequestURI)
}

// headers lists the headers by name. Go's server doesn't keep the order they came in.
func headers(r *http.Request) []*pb.Header {
	out := []*pb.Header{{Name: "Host", Value: []byte(r.Host)}}
	names := make([]string, 0, len(r.Header))
	for name := range r.Header {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, v := range r.Header[name] {
			out = append(out, &pb.Header{Name: name, Value: []byte(v)})
		}
	}
	return out
}
