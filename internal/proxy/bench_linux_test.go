package proxy

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

const (
	benchEnv = "BORDERLINE_BENCH_OUT" // where the results go; set by bench.sh
	roleEnv  = "BORDERLINE_BENCH_ROLE"
)

// TestBenchRole is not a test. It is the vendor and the proxy of the benchmark, which run
// as processes of their own so the proxy's memory can be measured alone.
func TestBenchRole(t *testing.T) {
	dir := os.Getenv("BORDERLINE_BENCH_DIR")
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	switch os.Getenv(roleEnv) {
	case "":
		t.Skip("only used by the benchmark")
	case "vendor":
		v := tlsVendor(t, func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) })
		write("vendor.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: v.Certificate().Raw}))
		fmt.Println("ready", v.URL)
	case "proxy":
		c := os.Getenv("BORDERLINE_BENCH_COLLECTOR")
		f := launchBench(t, c, dir)
		write("proxy.crt", f.CA())
		fmt.Println("ready", f.addr)
	case "collector":
		fmt.Println("ready", sensortest.Start(t).Addr())
	}
	_, _ = io.Copy(io.Discard, os.Stdin) // until the benchmark ends
}

type child struct {
	addr string
	pid  int
}

func role(t *testing.T, name, dir, collector string) child {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestBenchRole$", "-test.v", "-test.timeout=0")
	cmd.Env = append(os.Environ(), roleEnv+"="+name, "BORDERLINE_BENCH_DIR="+dir, "BORDERLINE_BENCH_COLLECTOR="+collector)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Wait() })
	for s := bufio.NewScanner(out); s.Scan(); {
		if addr, ok := strings.CutPrefix(s.Text(), "ready "); ok {
			go func() { _, _ = io.Copy(io.Discard, out) }()
			return child{addr, cmd.Process.Pid}
		}
	}
	t.Fatalf("%s did not start", name)
	return child{}
}

func (c child) memory(t *testing.T, field string) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", c.pid))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			var kb int
			_, _ = fmt.Sscan(v, &kb)
			return fmt.Sprintf("%.0f MiB", float64(kb)/1024)
		}
	}
	t.Fatalf("no %s", field)
	return ""
}

// resetPeak makes the kernel start measuring peak memory again.
func (c child) resetPeak(t *testing.T) {
	if err := os.WriteFile(fmt.Sprintf("/proc/%d/clear_refs", c.pid), []byte("5"), 0); err != nil {
		t.Fatal(err)
	}
}

func benchClient(t *testing.T, dir, proxyAddr string, keepAlive bool) *http.Client {
	pool := x509.NewCertPool()
	for _, name := range []string{"vendor.crt", "proxy.crt"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		pool.AppendCertsFromPEM(b)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, MaxIdleConnsPerHost: 64, DisableKeepAlives: !keepAlive}
	if proxyAddr != "" {
		tr.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr})
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}
}

// send makes n requests from several goroutines and returns how long each took.
func send(t *testing.T, c *http.Client, to string, n, parallel int, body func() io.Reader) []time.Duration {
	t.Helper()
	work := make(chan struct{}, n)
	for range n {
		work <- struct{}{}
	}
	close(work)
	var mu sync.Mutex
	var took []time.Duration
	var wg sync.WaitGroup
	for range parallel {
		wg.Go(func() {
			for range work {
				begun := time.Now()
				resp, err := c.Post(to, "application/json", body())
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				d := time.Since(begun)
				if resp.StatusCode != 200 {
					t.Errorf("status %s", resp.Status)
					return
				}
				mu.Lock()
				took = append(took, d)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return took
}

func at(d []time.Duration, percent int) float64 {
	slices.Sort(d)
	return float64(d[min(len(d)-1, len(d)*percent/100)].Microseconds()) / 1000
}

func TestMeasure(t *testing.T) {
	path := os.Getenv(benchEnv)
	if path == "" {
		t.Skip("takes a minute; run internal/proxy/bench.sh")
	}
	dir := t.TempDir()
	vendor := role(t, "vendor", dir, "")
	collector := role(t, "collector", dir, "")
	proxy := role(t, "proxy", dir, collector.addr)

	var out bytes.Buffer
	say := func(format string, a ...any) { _, _ = fmt.Fprintf(&out, format+"\n", a...) }
	say("# Proxy benchmark\n")
	say("Written by `internal/proxy/bench.sh` on %s. Don't edit.\n", time.Now().UTC().Format(time.DateOnly))
	say("%s, %s/%s, %d CPUs. App, proxy, collector and vendor are separate processes on one machine, talking TLS over loopback. "+
		"The collector only counts bytes: no matcher and no database. So this is the cost of the proxy itself, without network delay.\n",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU())

	idle := proxy.memory(t, "VmRSS")
	payload := bytes.Repeat([]byte("x"), 2048)
	small := func() io.Reader { return bytes.NewReader(payload) }

	say("## Added latency\n\nPOST with a 2 KiB body, milliseconds. Direct and proxied rounds alternate.\n")
	say("| Case | Requests | Path | p50 | p95 | p99 |\n|---|---|---|---|---|---|")
	proxy.resetPeak(t)
	for _, tt := range []struct {
		name            string
		keep            bool
		rounds, n, para int
	}{
		{"open connection, 1 at a time", true, 5, 1000, 1},
		{"open connection, 16 at a time", true, 5, 4000, 16},
		{"new connection each time, 1 at a time", false, 5, 100, 1},
	} {
		direct, through := benchClient(t, dir, "", tt.keep), benchClient(t, dir, proxy.addr, tt.keep)
		send(t, direct, vendor.addr, 100, tt.para, small) // warm up
		send(t, through, vendor.addr, 100, tt.para, small)
		var a, b []time.Duration
		for range tt.rounds {
			a = append(a, send(t, direct, vendor.addr, tt.n, tt.para, small)...)
			b = append(b, send(t, through, vendor.addr, tt.n, tt.para, small)...)
		}
		if t.Failed() {
			return
		}
		say("| %s | %d | direct | %.2f | %.2f | %.2f |", tt.name, len(a), at(a, 50), at(a, 95), at(a, 99))
		say("| | %d | proxy | %.2f | %.2f | %.2f |", len(b), at(b, 50), at(b, 95), at(b, 99))
		say("| | | **added** | %.2f | %.2f | %.2f |", at(b, 50)-at(a, 50), at(b, 95)-at(a, 95), at(b, 99)-at(a, 99))
	}
	smallPeak := proxy.memory(t, "VmHWM")

	say("\n## Memory of the proxy process\n\n| Load | Peak resident memory | Time, proxied | Time, direct |\n|---|---|---|---|")
	say("| idle | %s | | |", idle)
	say("| the small requests above | %s | | |", smallPeak)
	direct, through := benchClient(t, dir, "", true), benchClient(t, dir, proxy.addr, true)
	for _, tt := range []struct {
		name    string
		n, para int
		size    int64
	}{
		{"one 1 GiB body", 1, 1, 1 << 30},
		{"32 bodies of 64 MiB at once", 32, 32, 64 << 20},
	} {
		body := func() io.Reader { return &pattern{tt.size} }
		proxy.resetPeak(t)
		begun := time.Now()
		send(t, through, vendor.addr, tt.n, tt.para, body)
		proxied := time.Since(begun)
		peak := proxy.memory(t, "VmHWM")
		begun = time.Now()
		send(t, direct, vendor.addr, tt.n, tt.para, body)
		say("| %s | %s | %.1f s | %.1f s |", tt.name, peak, proxied.Seconds(), time.Since(begun).Seconds())
	}
	if t.Failed() {
		return
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func launchBench(t *testing.T, collector, dir string) fixture {
	b, err := os.ReadFile(filepath.Join(dir, "vendor.crt"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(b)
	return launchWith(t, sensortest.At(collector), fakeSources("bank"), roots)
}
