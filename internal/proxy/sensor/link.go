// Package sensor holds what the proxy and the eBPF sensor share: the connection to the
// collector, and finding out which pod owns an address.
package sensor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
)

const (
	// MaxFrame is the most body bytes sent in one message. The contract allows 65,536, but
	// gRPC keeps every message above 32 KiB in a 1 MiB buffer, which adds up quickly.
	MaxFrame = 32000
	// The collector allows 256 streams per connection. Staying below leaves room for
	// heartbeats and small reports.
	maxCaptures = 200
	reporters   = 8
	queueSize   = 1024
	heartbeat   = 10 * time.Second
	callTimeout = 10 * time.Second
)

// Link is a sensor's connection to the collector.
type Link struct {
	client    pb.CollectorServiceClient
	kind      pb.SensorKind
	instance  string
	namespace string

	// Stall is how long a request may wait for a slow collector before the rest of its
	// body goes unsearched. Finish is how long the collector has to answer after the end.
	Stall, Finish time.Duration

	dropped  atomic.Uint64
	captures chan struct{}
	queue    chan report
	workers  sync.WaitGroup

	registering sync.Mutex
	mu          sync.Mutex
	runID       string
	closed      bool
}

type report func(ctx context.Context, runID string) error

// NewLink needs a guard.Pass because what goes through it is captured traffic. Close it
// when done.
func NewLink(pass guard.Pass, conn grpc.ClientConnInterface, kind pb.SensorKind, instance string) (*Link, error) {
	if !pass.Valid() {
		return nil, fmt.Errorf("%w: the sensor needs a valid pass", guard.ErrRefused)
	}
	l := &Link{
		client: pb.NewCollectorServiceClient(conn), kind: kind, instance: instance, namespace: pass.Namespace(),
		Stall: 5 * time.Second, Finish: 30 * time.Second,
		captures: make(chan struct{}, maxCaptures), queue: make(chan report, queueSize),
	}
	for range reporters {
		l.workers.Go(func() {
			for r := range l.queue {
				l.deliver(r)
			}
		})
	}
	return l, nil
}

// Register announces the sensor and learns the run ID. It retries until ctx ends.
func (l *Link) Register(ctx context.Context) error {
	for first := true; ; first = false {
		err := l.beat(ctx)
		if err == nil {
			return nil
		}
		if code := status.Code(err); code == codes.PermissionDenied || code == codes.InvalidArgument {
			return err
		}
		if first {
			slog.Info("waiting for the collector", "error", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Heartbeat reports to the collector every 10 seconds until ctx ends.
func (l *Link) Heartbeat(ctx context.Context) {
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := l.beat(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("heartbeat failed", "error", err)
			}
		}
	}
}

// beat reports the lost events. Another run may have started since the last call, and
// losses from before it aren't that run's, so ask which run it is before giving the total.
func (l *Link) beat(ctx context.Context) error {
	l.registering.Lock()
	defer l.registering.Unlock()
	call := func(dropped uint64) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		r, err := l.client.ReportSensor(ctx, &pb.ReportSensorRequest{
			Kind: l.kind, Instance: l.instance, Namespace: l.namespace, DroppedEvents: dropped})
		return r.GetRunId(), err
	}
	id, err := call(0)
	if err != nil {
		return err
	}
	l.mu.Lock()
	if l.runID != id {
		slog.Info("joined run", "run_id", id)
		l.runID = id
		l.dropped.Store(0)
	}
	l.mu.Unlock()
	if n := l.dropped.Load(); n > 0 {
		_, err = call(n)
	}
	return err
}

// Drop counts events that were lost.
func (l *Link) Drop(n uint64) { l.dropped.Add(n) }

// Dropped is the number of events lost in this run.
func (l *Link) Dropped() uint64 { return l.dropped.Load() }

func (l *Link) run() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.runID
}

// Close sends what is queued and makes the last report. Captures must have ended.
func (l *Link) Close(ctx context.Context) error {
	l.mu.Lock()
	closed := l.closed
	l.closed = true
	if !closed {
		close(l.queue)
	}
	l.mu.Unlock()
	l.workers.Wait()
	if l.run() == "" {
		return nil // never registered, so there is nobody to tell
	}
	return l.beat(ctx)
}

// Connection reports one outbound connection. It doesn't wait for the collector.
func (l *Link) Connection(r *pb.ReportConnectionRequest) {
	r.ConnectionId = uuid.NewString()
	l.enqueue(func(ctx context.Context, runID string) error {
		r.RunId = runID
		_, err := l.client.ReportConnection(ctx, r)
		return err
	})
}

// Unreadable reports traffic that could not be read. It doesn't wait for the collector.
func (l *Link) Unreadable(src *pb.Source, dst *pb.Destination, reason pb.UnreadableReason, detail string) {
	r := &pb.ReportUnreadableRequest{UnreadableId: uuid.NewString(), Source: src, Destination: dst,
		Reason: reason, Detail: detail, SeenAt: timestamppb.Now()}
	l.enqueue(func(ctx context.Context, runID string) error {
		r.RunId = runID
		_, err := l.client.ReportUnreadable(ctx, r)
		return err
	})
}

func (l *Link) enqueue(r report) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.closed {
		select {
		case l.queue <- r:
			return
		default:
		}
	}
	l.dropped.Add(1)
}

func (l *Link) deliver(r report) {
	var err error
	for wait := 100 * time.Millisecond; wait < 2*time.Second; wait *= 2 {
		ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
		err = r(ctx, l.run())
		if status.Code(err) == codes.FailedPrecondition {
			// Another run started. The event was seen just now, so it belongs there.
			_ = l.beat(ctx)
		}
		cancel()
		switch status.Code(err) {
		case codes.OK, codes.AlreadyExists:
			return
		case codes.InvalidArgument, codes.PermissionDenied:
			l.lose(err)
			return
		}
		time.Sleep(wait)
	}
	l.lose(err)
}

func (l *Link) lose(err error) {
	slog.Warn("event lost", "error", err)
	l.dropped.Add(1)
}

// Capture streams one outgoing request to the collector. Methods must not be called at
// the same time.
type Capture struct {
	link      *Link
	frames    chan []byte
	end       *pb.CaptureEnd // set before frames is closed
	broken    chan struct{}  // closed when the stream failed
	ctx       context.Context
	cancel    context.CancelFunc
	truncated string
	ended     bool
}

// Capture starts a capture. It fills in the capture ID, run ID and time.
func (l *Link) Capture(start *pb.CaptureStart) *Capture {
	c := &Capture{link: l, frames: make(chan []byte, 4), broken: make(chan struct{})}
	// Not tied to the request: the app may hang up while its last bytes are on the way.
	c.ctx, c.cancel = context.WithCancel(context.Background())
	start.CaptureId, start.RunId, start.StartedAt = uuid.NewString(), l.run(), timestamppb.Now()
	timeout := time.NewTimer(l.Stall)
	defer timeout.Stop()
	select {
	case l.captures <- struct{}{}:
	case <-timeout.C:
		l.lose(errors.New("too many requests at once for the collector"))
		close(c.broken)
		c.cancel()
		return c
	}
	go func() {
		defer func() { <-l.captures }()
		defer c.cancel()
		if err := c.send(c.ctx, start); err != nil {
			close(c.broken)
			if status.Code(err) == codes.FailedPrecondition {
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
				defer cancel()
				_ = l.beat(ctx)
			}
			l.lose(err)
		}
	}()
	return c
}

func (c *Capture) send(ctx context.Context, start *pb.CaptureStart) error {
	stream, err := c.link.client.SendCapture(ctx)
	if err != nil {
		return err
	}
	// A failed Send only says EOF. The reason comes from CloseAndRecv.
	ok := stream.Send(&pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_Start{Start: start}}) == nil
	for ok {
		b, more := <-c.frames
		if !more {
			_ = stream.Send(&pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_End{End: c.end}})
			break
		}
		ok = stream.Send(&pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_Body{Body: b}}) == nil
	}
	_, err = stream.CloseAndRecv()
	if status.Code(err) == codes.AlreadyExists {
		return nil
	}
	return err
}

// Write forwards body bytes. If the collector is slow it waits, up to Stall. After that
// the rest of the body is skipped and the capture ends as truncated.
func (c *Capture) Write(p []byte) {
	for len(p) > 0 && c.truncated == "" && !c.ended {
		n := min(len(p), MaxFrame)
		frame := append([]byte(nil), p[:n]...)
		p = p[n:]
		select {
		case c.frames <- frame:
			continue
		case <-c.broken:
			return
		default:
		}
		timeout := time.NewTimer(c.link.Stall)
		select {
		case c.frames <- frame:
		case <-c.broken:
		case <-timeout.C:
			c.truncated = "the collector was too slow to take the whole body"
		}
		timeout.Stop()
	}
}

// End finishes the capture. An empty detail means the whole request was forwarded.
// Later calls do nothing.
func (c *Capture) End(detail string) {
	if c.ended {
		return
	}
	c.ended = true
	if c.truncated != "" {
		detail = c.truncated
	}
	c.end = &pb.CaptureEnd{Outcome: pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE, Detail: detail}
	if detail != "" {
		c.end.Outcome = pb.CaptureOutcome_CAPTURE_OUTCOME_TRUNCATED
	}
	close(c.frames)
	giveUp := time.AfterFunc(c.link.Finish, c.cancel)
	context.AfterFunc(c.ctx, func() { giveUp.Stop() })
}

// Wait returns when every capture has been answered, or ctx ends.
func (l *Link) Wait(ctx context.Context) {
	for n := range maxCaptures {
		select {
		case l.captures <- struct{}{}:
		case <-ctx.Done():
			for range n {
				<-l.captures
			}
			return
		}
	}
	for range maxCaptures {
		<-l.captures
	}
}
