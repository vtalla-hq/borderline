// Package sensortest holds a stand-in for the collector, for tests of the sensors. It
// records what arrives and searches nothing.
package sensortest

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
)

const keep = 1 << 20

// Labels is a guard.NamespaceReader with fixed labels.
type Labels map[string]string

// Labels implements guard.NamespaceReader.
func (l Labels) Labels(context.Context, string) (map[string]string, error) { return l, nil }

// Labelled is a namespace that passes the guard.
var Labelled = Labels{guard.Label: guard.Value}

// Pass returns a valid pass for a namespace.
func Pass(t testing.TB, namespace string) guard.Pass {
	t.Helper()
	p, err := guard.Check(t.Context(), Labelled, namespace)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Capture is one received request. Body holds at most the first MiB.
type Capture struct {
	Start *pb.CaptureStart
	Body  []byte
	Size  int
	End   *pb.CaptureEnd // nil if the stream broke
}

// Header returns a header's values.
func (c Capture) Header(name string) (out []string) {
	for _, h := range c.Start.GetHeaders() {
		if h.GetName() == name {
			out = append(out, string(h.GetValue()))
		}
	}
	return out
}

// Collector records what sensors send.
type Collector struct {
	pb.UnimplementedCollectorServiceServer
	server *grpc.Server
	addr   string

	mu          sync.Mutex
	runID       string
	frozen      chan struct{}
	captures    []Capture
	connections []*pb.ReportConnectionRequest
	unreadable  []*pb.ReportUnreadableRequest
	beats       []*pb.ReportSensorRequest
}

// Start runs a collector on a loopback port until the test ends.
func Start(t testing.TB) *Collector {
	t.Helper()
	c := &Collector{runID: "r001-00000001"}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.addr = l.Addr().String()
	c.server = grpc.NewServer(grpc.MaxConcurrentStreams(256)) // like the real one
	pb.RegisterCollectorServiceServer(c.server, c)
	go func() { _ = c.server.Serve(l) }()
	t.Cleanup(func() { c.Thaw(); c.server.Stop() })
	return c
}

// At stands for a collector in another process. Only Link works on it.
func At(addr string) *Collector { return &Collector{addr: addr} }

// Addr is where it listens.
func (c *Collector) Addr() string { return c.addr }

// Link connects a sensor to it.
func (c *Collector) Link(t testing.TB, namespace string, kind pb.SensorKind) *sensor.Link {
	t.Helper()
	conn, err := grpc.NewClient(c.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	l, err := sensor.NewLink(Pass(t, namespace), conn, kind, "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = l.Close(ctx)
		_ = conn.Close()
	})
	return l
}

// SetRun makes it serve another run.
func (c *Collector) SetRun(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runID = id
}

// Freeze makes captures stop being read, like a matcher that hangs.
func (c *Collector) Freeze() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.frozen = make(chan struct{})
}

// Thaw undoes Freeze.
func (c *Collector) Thaw() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen != nil {
		close(c.frozen)
		c.frozen = nil
	}
}

func (c *Collector) check(runID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if runID != c.runID {
		return status.Error(codes.FailedPrecondition, "wrong run")
	}
	return nil
}

// ReportSensor implements the service.
func (c *Collector) ReportSensor(_ context.Context, r *pb.ReportSensorRequest) (*pb.ReportSensorResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.beats = append(c.beats, r)
	return &pb.ReportSensorResponse{RunId: c.runID}, nil
}

// SendCapture implements the service.
func (c *Collector) SendCapture(s grpc.ClientStreamingServer[pb.SendCaptureRequest, pb.SendCaptureResponse]) error {
	first, err := s.Recv()
	if err != nil {
		return err
	}
	if first.GetStart() == nil {
		return status.Error(codes.InvalidArgument, "no start")
	}
	if err := c.check(first.GetStart().GetRunId()); err != nil {
		return err
	}
	c.mu.Lock()
	frozen := c.frozen
	c.mu.Unlock()
	if frozen != nil {
		select {
		case <-frozen:
		case <-s.Context().Done():
		}
	}
	got := Capture{Start: first.GetStart()}
	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.captures = append(c.captures, got)
	}()
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return status.Error(codes.InvalidArgument, "no end")
		}
		if err != nil {
			return err
		}
		if m.GetEnd() != nil {
			got.End = m.GetEnd()
			return s.SendAndClose(&pb.SendCaptureResponse{})
		}
		if len(m.GetBody()) > 65536 {
			return status.Error(codes.InvalidArgument, "frame too big")
		}
		got.Size += len(m.GetBody())
		got.Body = append(got.Body, m.GetBody()[:min(len(m.GetBody()), keep-len(got.Body))]...)
	}
}

// ReportConnection implements the service.
func (c *Collector) ReportConnection(_ context.Context, r *pb.ReportConnectionRequest) (*pb.ReportConnectionResponse, error) {
	if err := c.check(r.GetRunId()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.connections = append(c.connections, r)
	return &pb.ReportConnectionResponse{}, nil
}

// ReportUnreadable implements the service.
func (c *Collector) ReportUnreadable(_ context.Context, r *pb.ReportUnreadableRequest) (*pb.ReportUnreadableResponse, error) {
	if err := c.check(r.GetRunId()); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unreadable = append(c.unreadable, r)
	return &pb.ReportUnreadableResponse{}, nil
}

func snapshot[T any](c *Collector, s *[]T) []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]T(nil), *s...)
}

// Captures returns what arrived so far.
func (c *Collector) Captures() []Capture { return snapshot(c, &c.captures) }

// Connections returns what arrived so far.
func (c *Collector) Connections() []*pb.ReportConnectionRequest { return snapshot(c, &c.connections) }

// Unreadable returns what arrived so far.
func (c *Collector) Unreadable() []*pb.ReportUnreadableRequest { return snapshot(c, &c.unreadable) }

// Beats returns the ReportSensor calls so far.
func (c *Collector) Beats() []*pb.ReportSensorRequest { return snapshot(c, &c.beats) }

// Wait polls until list has n entries and returns them.
func Wait[T any](t testing.TB, list func() []T, n int) []T {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if got := list(); len(got) >= n {
			return got
		}
	}
	t.Fatalf("got %d entries, want %d", len(list()), n)
	return nil
}
