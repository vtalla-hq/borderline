package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
)

type tunnelKey struct{}

// tunnel is the app's side of a CONNECT request. After decryption it is handed to the
// HTTP server like any other connection.
type tunnel struct {
	net.Conn
	reader      *bufio.Reader // holds the bytes sniffed so far
	scheme      string
	authority   string // host:port the app asked for
	source      *pb.Source
	destination func(ip string) *pb.Destination
	transport   *http.Transport
	onClose     func()

	// Go's server answers broken requests by itself. These notice when it does.
	http1     bool
	handled   atomic.Bool // at least one request got through
	answering atomic.Bool // a request is being answered
	rejected  atomic.Bool
}

func (t *tunnel) Read(b []byte) (int, error) { return t.reader.Read(b) }

func (t *tunnel) Write(b []byte) (int, error) {
	if t.http1 && !t.answering.Load() {
		t.rejected.Store(true) // an answer without a request is an error message
	}
	return t.Conn.Write(b)
}

func (t *tunnel) Close() error {
	t.onClose()
	return t.Conn.Close()
}

// CloseWrite tells the app that no more is coming.
func (t *tunnel) CloseWrite() error {
	if c, ok := t.Conn.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return t.Close()
}

// tunnelListener gives decrypted tunnels to the HTTP server, and remembers all open
// tunnels because the server forgets connections that were taken over from it.
type tunnelListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
	mu    sync.Mutex
	open  map[net.Conn]bool
}

func (l *tunnelListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *tunnelListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *tunnelListener) Addr() net.Addr { return &net.TCPAddr{} }

// track returns a function that forgets the connection.
func (l *tunnelListener) track(c net.Conn) func() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.open == nil {
		l.open = map[net.Conn]bool{}
	}
	l.open[c] = true
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.open, c)
	}
}

func (l *tunnelListener) closeAll() {
	_ = l.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	for c := range l.open {
		_ = c.Close()
	}
}

// connect answers a CONNECT request and finds out what is inside the tunnel.
func (p *Proxy) connect(w http.ResponseWriter, r *http.Request, source *pb.Source) {
	authority := r.Host
	if _, _, err := net.SplitHostPort(authority); err != nil {
		authority = net.JoinHostPort(strings.Trim(authority, "[]"), "443")
	}
	dest, err := destination(authority)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	t := &tunnel{Conn: conn, reader: buffered.Reader, scheme: "http", authority: authority, source: source, destination: dest}
	t.onClose = p.tunnel.track(conn)
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = t.Close()
		return
	}
	// The request's context ends with this handler, and the tunnel outlives it.
	p.open(context.WithoutCancel(r.Context()), t)
}

// open looks at the opening bytes and picks a way to handle the tunnel. It takes over t.
func (p *Proxy) open(ctx context.Context, t *tunnel) {
	kind, err := sniff(t, p.sniffWait)
	switch kind {
	case sentNothing:
		_ = t.Close() // nothing was sent, so nothing was missed
	case sentTLS:
		p.intercept(ctx, t)
	case sentHTTP1, sentHTTP2:
		p.serve(t, kind, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamCAs})
	default:
		p.relay(ctx, t, nil, unsupported(kind, err))
	}
}

func unsupported(k kind, err error) string {
	if k == silent {
		return "the app waited for the server to speak, which HTTP never does; passed on unread"
	}
	if err != nil {
		return "not HTTP or TLS (" + err.Error() + "); passed on unread"
	}
	return "not HTTP or TLS; passed on unread"
}

// intercept decrypts a TLS connection with a certificate from the run's own authority.
func (p *Proxy) intercept(ctx context.Context, outer *tunnel) {
	notRead := func(detail string) {
		_ = outer.Close()
		p.Link.Unreadable(outer.source, outer.destination(""), pb.UnreadableReason_UNREADABLE_REASON_TLS_NOT_INTERCEPTED, detail)
	}
	host, _, _ := net.SplitHostPort(outer.authority) // checked in connect
	var offered []string
	conn := tls.Server(outer, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName != "" {
				host = strings.ToLower(hello.ServerName)
			}
			offered = hello.SupportedProtos
			cert, err := p.ca.issue(host)
			if err != nil {
				return nil, err
			}
			cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*cert}}
			// Some other protocol inside TLS: don't fail the handshake over its name.
			if slices.Contains(offered, "h2") || slices.Contains(offered, "http/1.1") {
				cfg.NextProtos = []string{"h2", "http/1.1"}
			}
			return cfg, nil
		},
	})
	shake, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := conn.HandshakeContext(shake)
	cancel()
	if err != nil {
		notRead("the app did not accept the test certificate (it may pin its own, or not trust the test CA): " + err.Error())
		return
	}

	t := &tunnel{Conn: conn, reader: bufio.NewReader(conn), scheme: "https", authority: outer.authority,
		source: outer.source, destination: outer.destination, onClose: func() {}} // closing conn closes outer
	if d := outer.destination(""); d.GetHost() == "" && host != "" && net.ParseIP(host) == nil {
		// The app connected to a bare address but named the host in the handshake.
		t.destination = func(ip string) *pb.Destination {
			d := outer.destination(ip)
			d.Host = strings.TrimSuffix(host, ".")
			return d
		}
	}
	upstream := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.UpstreamCAs, ServerName: host}
	wait := p.sniffWait
	if conn.ConnectionState().NegotiatedProtocol != "" {
		wait = idleTimeout // it said it is HTTP, so it may take its time
	}
	kind, err := sniff(t, wait)
	switch kind {
	case sentNothing:
		// With TLS 1.3, and with pinning done by the app itself, a refusal only shows here.
		detail := "the app closed the connection right after the handshake (it may pin its own certificate, or not have needed the connection)"
		if err != nil && !errors.Is(err, io.EOF) {
			detail = "the app did not accept the test certificate: " + err.Error()
		}
		notRead(detail)
	case sentHTTP1, sentHTTP2:
		p.serve(t, kind, upstream)
	default:
		upstream.NextProtos = offered
		p.relay(ctx, t, upstream, "TLS was decrypted, but inside: "+unsupported(kind, err))
	}
}

// serve hands the tunnel to the HTTP server. Each tunnel has its own transport, so its
// requests go to the address and server name the app asked for.
func (p *Proxy) serve(t *tunnel, k kind, upstream *tls.Config) {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(k == sentHTTP1 || t.scheme == "https")
	protocols.SetHTTP2(k == sentHTTP2 && t.scheme == "https")
	protocols.SetUnencryptedHTTP2(k == sentHTTP2 && t.scheme == "http")
	t.transport = p.transport(upstream, protocols)
	t.http1 = k == sentHTTP1
	select {
	case p.tunnel.conns <- t:
	case <-p.tunnel.done:
		_ = t.Close()
	}
}

// tunnelState notices requests that the HTTP server rejected before the proxy saw them.
func (p *Proxy) tunnelState(t *tunnel, s http.ConnState) {
	switch s {
	case http.StateIdle:
		t.answering.Store(false)
	case http.StateClosed:
		t.transport.CloseIdleConnections()
		if !t.handled.Load() || t.rejected.Load() {
			p.Link.Unreadable(t.source, t.destination(""), pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL,
				"it looked like HTTP but held a request that is not valid; that request was not passed on")
		}
	}
}

// relay passes a connection on without reading it, and says so in the report. With a
// TLS config the vendor's side is encrypted again.
func (p *Proxy) relay(ctx context.Context, t *tunnel, secure *tls.Config, detail string) {
	defer func() { _ = t.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	up, err := p.dialer.DialContext(ctx, "tcp", t.authority)
	ip := ""
	if err == nil {
		ip = remoteIP(up)
		if secure != nil {
			c := tls.Client(up, secure)
			if err = c.HandshakeContext(ctx); err != nil {
				_ = up.Close()
			}
			up = c
		}
	}
	if err != nil {
		detail += "; it could not be delivered: " + err.Error()
	}
	p.Link.Unreadable(t.source, t.destination(ip), pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL, detail)
	if err != nil {
		return
	}
	defer p.tunnel.track(up)()
	defer func() { _ = up.Close() }()
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = io.Copy(up, t)
		_ = up.(interface{ CloseWrite() error }).CloseWrite()
	})
	_, err = io.Copy(t, up)
	_ = t.CloseWrite()
	if err != nil {
		_ = up.Close()
		slog.Debug("relay ended", "error", err)
	}
	wg.Wait()
}

type kind int

const (
	undecided   kind = iota
	sentNothing      // closed without a byte
	silent           // still open, no byte
	sentTLS
	sentHTTP1
	sentHTTP2
	sentOther
)

var (
	http2Preface = []byte("PRI * HTTP/2.0")
	methods      = [][]byte{[]byte("GET "), []byte("POST "), []byte("PUT "), []byte("PATCH "), []byte("DELETE "),
		[]byte("HEAD "), []byte("OPTIONS "), []byte("TRACE "), []byte("CONNECT ")}
)

// sniff looks at the opening bytes without consuming them.
func sniff(t *tunnel, wait time.Duration) (kind, error) {
	_ = t.SetReadDeadline(time.Now().Add(wait))
	defer func() { _ = t.SetReadDeadline(time.Time{}) }()
	for n := 1; ; {
		b, err := t.reader.Peek(n)
		if err == nil {
			b, _ = t.reader.Peek(t.reader.Buffered())
		}
		if k := guess(b, t.scheme == "http"); k != undecided {
			return k, nil
		}
		switch {
		case err == nil:
			n = len(b) + 1
		case len(b) > 0:
			return sentOther, err
		case errors.Is(err, os.ErrDeadlineExceeded):
			return silent, nil
		default:
			return sentNothing, err
		}
	}
}

func guess(b []byte, allowTLS bool) kind {
	if len(b) == 0 {
		return undecided
	}
	if allowTLS && b[0] == 0x16 { // a handshake record
		return sentTLS
	}
	if bytes.HasPrefix(b, http2Preface) {
		return sentHTTP2
	}
	if bytes.HasPrefix(http2Preface, b) {
		return undecided
	}
	for _, m := range methods {
		if bytes.HasPrefix(b, m) {
			return sentHTTP1
		}
		if bytes.HasPrefix(m, b) {
			return undecided
		}
	}
	return sentOther
}
