// Package collector is the gRPC server the sensors report to. It runs every captured
// request through the matcher and stores the result. One collector serves one run.
package collector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/match"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/store"
)

const (
	maxFrame      = 65536
	maxPath       = 512
	locateTimeout = 5 * time.Second
	saveTimeout   = 30 * time.Second
)

// Server implements the collector and report services.
type Server struct {
	pb.UnimplementedCollectorServiceServer
	pb.UnimplementedReportServiceServer

	pass    guard.Pass
	runID   string
	store   *store.Store
	matcher match.Matcher
	locator model.Locator

	mu        sync.Mutex
	kinds     map[pb.SensorKind]bool
	ready     chan struct{} // closed once a proxy and an eBPF sensor have reported
	locations map[string]func() model.Location
}

// New needs a guard.Pass because everything it handles is captured traffic.
func New(pass guard.Pass, runID string, st *store.Store, m match.Matcher, loc model.Locator) (*Server, error) {
	if !pass.Valid() {
		return nil, fmt.Errorf("%w: the collector needs a valid pass", guard.ErrRefused)
	}
	return &Server{
		pass: pass, runID: runID, store: st, matcher: m, locator: loc,
		kinds: map[pb.SensorKind]bool{}, ready: make(chan struct{}), locations: map[string]func() model.Location{},
	}, nil
}

// GRPC returns a gRPC server with both services registered.
func (s *Server) GRPC(creds credentials.TransportCredentials) *grpc.Server {
	g := grpc.NewServer(grpc.Creds(creds), grpc.MaxConcurrentStreams(256))
	pb.RegisterCollectorServiceServer(g, s)
	pb.RegisterReportServiceServer(g, s)
	return g
}

// Ready is closed once at least one proxy and one eBPF sensor have reported.
func (s *Server) Ready() <-chan struct{} { return s.ready }

// ReportSensor implements CollectorService.
func (s *Server) ReportSensor(ctx context.Context, r *pb.ReportSensorRequest) (*pb.ReportSensorResponse, error) {
	kind, ok := map[pb.SensorKind]string{pb.SensorKind_SENSOR_KIND_PROXY: "proxy", pb.SensorKind_SENSOR_KIND_EBPF: "ebpf"}[r.GetKind()]
	if !ok || r.GetInstance() == "" {
		return nil, status.Error(codes.InvalidArgument, "kind and instance are required")
	}
	if !s.pass.Allows(r.GetNamespace()) {
		return nil, s.denied(r.GetNamespace())
	}
	dropped := int64(min(r.GetDroppedEvents(), math.MaxInt64)) //nolint:gosec // capped
	if err := s.store.SaveSensor(ctx, s.runID, kind, clean(r.GetInstance()), dropped); err != nil {
		return nil, internal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kinds[r.GetKind()] = true
	if len(s.kinds) == 2 {
		select {
		case <-s.ready:
		default:
			close(s.ready)
		}
	}
	return &pb.ReportSensorResponse{RunId: s.runID}, nil
}

// SendCapture implements CollectorService.
func (s *Server) SendCapture(stream grpc.ClientStreamingServer[pb.SendCaptureRequest, pb.SendCaptureResponse]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	start := first.GetStart()
	if start == nil {
		return status.Error(codes.InvalidArgument, "the opening frame must be start")
	}
	if err := s.check(start.GetCaptureId(), start.GetRunId(), start.GetSource(), start.GetDestination(), start.GetStartedAt()); err != nil {
		return err
	}
	// If the sensor dies halfway, what it sent must still be searched and stored.
	ctx := context.WithoutCancel(stream.Context())

	dest := s.destination(ctx, start.GetDestination())
	c := store.Capture{
		ID: start.GetCaptureId(), RunID: s.runID, Source: source(start.GetSource()), Destination: dest,
		Method: clean(start.GetMethod()), Path: path(start.GetUrl()), StartedAt: start.GetStartedAt().AsTime(),
	}
	base := match.Input{CaptureID: c.ID, Workload: c.Source.Workload, Destination: name(dest)}

	in := base
	in.Part, in.Body = match.URL, bytes.NewReader(start.GetUrl())
	if err := s.scan(ctx, &c, in); err != nil {
		return internal(err)
	}
	bodyIn := base
	bodyIn.Part = match.Body
	for _, h := range start.GetHeaders() {
		in := base
		in.Part, in.HeaderName, in.Body = match.Header, h.GetName(), bytes.NewReader(h.GetValue())
		if err := s.scan(ctx, &c, in); err != nil {
			return internal(err)
		}
		switch strings.ToLower(h.GetName()) {
		case "content-type":
			bodyIn.ContentType = string(h.GetValue())
		case "content-encoding":
			// Several headers mean the same as one with a list, in the order they were applied.
			bodyIn.ContentEncoding = strings.TrimPrefix(bodyIn.ContentEncoding+", "+string(h.GetValue()), ", ")
		}
	}

	truncated, badFrame, err := s.body(ctx, stream, &c, bodyIn)
	if err != nil {
		return internal(err)
	}
	if truncated != "" {
		c.Unreadable = append(c.Unreadable, unreadable("truncated", truncated, c.StartedAt))
	}
	ctx, cancel := context.WithTimeout(ctx, saveTimeout)
	defer cancel()
	found, err := s.store.SaveCapture(ctx, c)
	if err != nil {
		return saved(err)
	}
	if badFrame != nil {
		return badFrame
	}
	return stream.SendAndClose(&pb.SendCaptureResponse{Findings: uint32(found)}) //nolint:gosec // small count
}

// body feeds frames to the matcher as they arrive. truncated says why the body is
// incomplete, if it is. badFrame is a protocol error to return after storing the rest.
func (s *Server) body(ctx context.Context, stream grpc.ClientStreamingServer[pb.SendCaptureRequest, pb.SendCaptureResponse], c *store.Capture, in match.Input) (truncated string, badFrame, err error) {
	r, w := io.Pipe()
	in.Body = r
	done := make(chan error, 1)
	go func() {
		err := s.scan(ctx, c, in)
		if err == nil {
			// A matcher that stops early must not block the sensor.
			_, err = io.Copy(io.Discard, r)
		}
		_ = r.CloseWithError(errors.Join(errors.New("matcher stopped"), err))
		done <- err
	}()

	bad := func(msg string) {
		truncated, badFrame = "sensor broke the protocol: "+msg, status.Error(codes.InvalidArgument, msg)
	}
	var size int64
loop:
	for {
		msg, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			truncated = "the sensor closed the stream without an end frame"
			break
		}
		if err != nil {
			truncated = "the connection to the sensor broke"
			break
		}
		switch f := msg.GetFrame().(type) {
		case *pb.SendCaptureRequest_Body:
			if len(f.Body) > maxFrame {
				bad(fmt.Sprintf("a body frame may hold at most %d bytes", maxFrame))
				break loop
			}
			size += int64(len(f.Body))
			if _, err := w.Write(f.Body); err != nil {
				break loop // the matcher failed; its error comes from done
			}
		case *pb.SendCaptureRequest_End:
			switch f.End.GetOutcome() {
			case pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE:
			case pb.CaptureOutcome_CAPTURE_OUTCOME_TRUNCATED:
				truncated = "the sensor did not forward the whole body: " + f.End.GetDetail()
			default:
				bad("end frame has no outcome")
			}
			break loop
		default:
			bad("expected a body or end frame")
			break loop
		}
	}
	_ = w.Close()
	err = <-done
	// Written here, not above, because the matcher goroutine also uses c.
	c.BodyBytes = size
	return truncated, badFrame, err
}

// scan runs the matcher over one part and adds what it found to c.
func (s *Server) scan(ctx context.Context, c *store.Capture, in match.Input) error {
	res, err := s.matcher.Scan(ctx, in)
	if err != nil {
		return fmt.Errorf("matcher: %w", err)
	}
	for _, h := range res.Hits {
		excerpt := h.Excerpt
		if in.Part == match.Header {
			// Headers carry credentials, so keep nothing but the value.
			excerpt = h.Marker.Value
		}
		field := string(h.Marker.Field)
		c.Findings = append(c.Findings, model.Finding{
			ID: uuid.NewString(), Field: field,
			Fingerprint: model.Fingerprint(field, c.Source.Workload, c.Destination.Host, c.Destination.IP),
			Marker:      model.Marker{RunID: h.Marker.RunID, PersonID: h.Marker.PersonID, Value: h.Marker.Value},
			Evidence: model.Evidence{Part: string(in.Part), Header: clean(in.HeaderName), Steps: h.Steps,
				Offset: h.Offset, Excerpt: clean(excerpt), JoinedWith: h.JoinedWith},
		})
	}
	for _, g := range res.Gaps {
		where := string(in.Part)
		if in.HeaderName != "" {
			where += " " + in.HeaderName
		}
		c.Unreadable = append(c.Unreadable, unreadable(string(g.Reason), where+": "+g.Detail, c.StartedAt))
	}
	return nil
}

// ReportConnection implements CollectorService.
func (s *Server) ReportConnection(ctx context.Context, r *pb.ReportConnectionRequest) (*pb.ReportConnectionResponse, error) {
	if err := s.check(r.GetConnectionId(), r.GetRunId(), r.GetSource(), r.GetDestination(), r.GetStartedAt()); err != nil {
		return nil, err
	}
	route, ok := map[pb.Route]string{pb.Route_ROUTE_PROXY: "proxy", pb.Route_ROUTE_CLUSTER: "cluster", pb.Route_ROUTE_DIRECT: "direct"}[r.GetRoute()]
	if !ok || r.GetProtocol() != "tcp" && r.GetProtocol() != "udp" {
		return nil, status.Error(codes.InvalidArgument, "route is required and protocol must be tcp or udp")
	}
	c := store.Connection{ID: r.GetConnectionId(), RunID: s.runID, Source: source(r.GetSource()),
		Protocol: r.GetProtocol(), Route: route, StartedAt: r.GetStartedAt().AsTime()}
	var u *model.Unreadable
	if route == "direct" {
		c.Destination = s.destination(ctx, r.GetDestination())
		v := unreadable("bypassed_proxy", r.GetProtocol()+" connection left the cluster without the proxy", c.StartedAt)
		u = &v
	} else {
		// Nothing left the cluster on this connection, so there is no place to look up.
		c.Destination = address(r.GetDestination())
		c.Destination.Location = model.UnknownLocation("The connection stayed inside the cluster.")
	}
	return &pb.ReportConnectionResponse{}, saved(s.store.SaveConnection(ctx, c, u))
}

// ReportUnreadable implements CollectorService.
func (s *Server) ReportUnreadable(ctx context.Context, r *pb.ReportUnreadableRequest) (*pb.ReportUnreadableResponse, error) {
	if err := s.check(r.GetUnreadableId(), r.GetRunId(), r.GetSource(), r.GetDestination(), r.GetSeenAt()); err != nil {
		return nil, err
	}
	reason, ok := map[pb.UnreadableReason]string{
		pb.UnreadableReason_UNREADABLE_REASON_TLS_NOT_INTERCEPTED:  "tls_not_intercepted",
		pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL: "unsupported_protocol",
	}[r.GetReason()]
	if !ok {
		return nil, status.Error(codes.InvalidArgument, "sensors may only report TLS_NOT_INTERCEPTED or UNSUPPORTED_PROTOCOL")
	}
	u := unreadable(reason, r.GetDetail(), r.GetSeenAt().AsTime())
	u.ID, u.Source, u.Destination = r.GetUnreadableId(), source(r.GetSource()), s.destination(ctx, r.GetDestination())
	return &pb.ReportUnreadableResponse{}, saved(s.store.SaveUnreadable(ctx, s.runID, u))
}

// GetReport implements ReportService.
func (s *Server) GetReport(ctx context.Context, r *pb.GetReportRequest) (*pb.GetReportResponse, error) {
	if err := s.checkRun(r.GetRunId()); err != nil {
		return nil, err
	}
	rep, err := s.store.Report(ctx, s.runID)
	if err != nil {
		return nil, internal(err)
	}
	var b bytes.Buffer
	if err := rep.WriteJSON(&b); err != nil {
		return nil, internal(err)
	}
	return &pb.GetReportResponse{ReportJson: b.Bytes()}, nil
}

func (s *Server) check(id, runID string, src *pb.Source, d *pb.Destination, at *timestamppb.Timestamp) error {
	if err := s.checkRun(runID); err != nil {
		return err
	}
	if !s.pass.Allows(src.GetNamespace()) {
		return s.denied(src.GetNamespace())
	}
	if len(id) != 36 || uuid.Validate(id) != nil {
		return status.Error(codes.InvalidArgument, "the ID must be a UUID")
	}
	if d.GetPort() < 1 || d.GetPort() > 65535 || d.GetHost() == "" && d.GetIp() == "" {
		return status.Error(codes.InvalidArgument, "the destination needs a port, and a host or an IP")
	}
	if d.GetIp() != "" {
		if _, err := netip.ParseAddr(d.GetIp()); err != nil {
			return status.Error(codes.InvalidArgument, "the destination IP is not valid")
		}
	}
	if !at.IsValid() {
		return status.Error(codes.InvalidArgument, "a timestamp is required")
	}
	return nil
}

func (s *Server) checkRun(runID string) error {
	if runID != s.runID {
		return status.Errorf(codes.FailedPrecondition, "this collector serves run %s, not %q", s.runID, runID)
	}
	return nil
}

func (s *Server) denied(namespace string) error {
	return status.Errorf(codes.PermissionDenied, "namespace %q has not passed the safety guard", namespace)
}

// destination adds the location. Each place is looked up once per run.
func (s *Server) destination(ctx context.Context, d *pb.Destination) model.Destination {
	dest := address(d)
	key := dest.Host + "|" + dest.IP
	s.mu.Lock()
	lookup, ok := s.locations[key]
	if !ok {
		lookup = sync.OnceValue(func() model.Location { return s.locate(context.WithoutCancel(ctx), dest) })
		s.locations[key] = lookup
	}
	s.mu.Unlock()
	dest.Location = lookup()
	dest.Vendor = dest.Location.Vendor
	return dest
}

func (s *Server) locate(ctx context.Context, d model.Destination) model.Location {
	ctx, cancel := context.WithTimeout(ctx, locateTimeout)
	defer cancel()
	ip, _ := netip.ParseAddr(d.IP) // checked earlier; the zero Addr means no IP
	loc, err := s.locator.Locate(ctx, d.Host, ip)
	if err == nil {
		err = loc.Validate()
	}
	if err != nil {
		return model.UnknownLocation("The location lookup failed: " + err.Error())
	}
	return loc
}

func address(d *pb.Destination) model.Destination {
	out := model.Destination{Host: strings.ToLower(strings.TrimSuffix(clean(d.GetHost()), ".")), Port: int(d.GetPort())}
	if ip, err := netip.ParseAddr(d.GetIp()); err == nil {
		out.IP = ip.Unmap().String() // one spelling per address
	}
	return out
}

func name(d model.Destination) string {
	if d.Host != "" {
		return d.Host
	}
	return d.IP
}

func source(s *pb.Source) model.Source {
	return model.Source{Namespace: s.GetNamespace(), Workload: clean(s.GetWorkload()), Pod: clean(s.GetPod()), IP: clean(s.GetIp())}
}

// path drops the query string, which often holds API keys.
func path(raw []byte) string {
	u, err := url.Parse(string(raw))
	if err != nil {
		return ""
	}
	p := u.EscapedPath()
	return clean(p[:min(len(p), maxPath)])
}

func unreadable(reason, detail string, at time.Time) model.Unreadable {
	return model.Unreadable{ID: uuid.NewString(), Reason: reason, Detail: clean(detail), SeenAt: at}
}

// clean makes text PostgreSQL accepts: valid UTF-8 without NUL.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}

func internal(err error) error { return status.Error(codes.Internal, err.Error()) }

func saved(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrDuplicate):
		return status.Error(codes.AlreadyExists, "this ID was already stored")
	}
	return internal(err)
}
