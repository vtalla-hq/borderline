package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/dbtest"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/match"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/people"
	"github.com/vtalla-hq/borderline/internal/store"
)

type labels map[string]string

func (l labels) Labels(context.Context, string) (map[string]string, error) { return l, nil }

type locatorFunc func() (model.Location, error)

func (f locatorFunc) Locate(context.Context, string, netip.Addr) (model.Location, error) { return f() }

type fixture struct {
	pb.CollectorServiceClient
	reports pb.ReportServiceClient
	server  *Server
	file    people.File
	store   *store.Store
}

func start(t *testing.T, matcher match.Matcher, locator model.Locator) fixture {
	t.Helper()
	st, err := store.Open(t.Context(), dbtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	file, err := st.CreateRun(t.Context(), "bank", "plaintext", 2)
	if err != nil {
		t.Fatal(err)
	}
	if matcher == nil {
		matcher = match.NewPlaintext(file.Markers())
	}
	pass, err := guard.Check(t.Context(), labels{guard.Label: guard.Value}, "bank")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(pass, file.RunID, st, matcher, locator)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := s.GRPC(insecure.NewCredentials())
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.GracefulStop)
	conn, err := grpc.NewClient(l.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return fixture{pb.NewCollectorServiceClient(conn), pb.NewReportServiceClient(conn), s, file, st}
}

func (f fixture) start() *pb.CaptureStart {
	return &pb.CaptureStart{
		CaptureId: uuid.NewString(), RunId: f.file.RunID, Method: "POST", Url: []byte("https://logs.example/v1?key=secret"),
		Source:      &pb.Source{Namespace: "bank", Workload: "api"},
		Destination: &pb.Destination{Host: "Logs.Example.", Ip: "::ffff:192.0.2.1", Port: 443}, StartedAt: timestamppb.Now(),
	}
}

func startFrame(s *pb.CaptureStart) *pb.SendCaptureRequest {
	return &pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_Start{Start: s}}
}

func bodyFrame(b string) *pb.SendCaptureRequest {
	return &pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_Body{Body: []byte(b)}}
}

func endFrame(o pb.CaptureOutcome) *pb.SendCaptureRequest {
	return &pb.SendCaptureRequest{Frame: &pb.SendCaptureRequest_End{End: &pb.CaptureEnd{Outcome: o}}}
}

const complete = pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE

func (f fixture) send(t *testing.T, frames ...*pb.SendCaptureRequest) (*pb.SendCaptureResponse, error) {
	t.Helper()
	stream, err := f.SendCapture(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, fr := range frames {
		if stream.Send(fr) != nil {
			break // the server's own error comes from CloseAndRecv
		}
	}
	return stream.CloseAndRecv()
}

func (f fixture) report(t *testing.T) model.Report {
	t.Helper()
	r, err := f.store.Report(t.Context(), f.file.RunID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if status.Code(err) != want {
		t.Errorf("got %v, want %v", err, want)
	}
}

func TestNewNeedsAPass(t *testing.T) {
	if _, err := New(guard.Pass{}, "", nil, nil, nil); !errors.Is(err, guard.ErrRefused) {
		t.Errorf("got %v", err)
	}
}

func TestCaptureFindsValuesInEveryPart(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	p := f.file.People[0]
	s := f.start()
	s.Url = []byte("https://logs.example/u/" + p.GivenName + "?key=secret&f=" + p.FamilyName)
	s.Headers = []*pb.Header{
		{Name: "Authorization", Value: []byte("Bearer topsecret " + p.Email)},
		{Name: "X-Raw", Value: []byte{0xff, 0x00}},
	}
	// The account number is cut in two by the frames.
	resp, err := f.send(t, startFrame(s), bodyFrame("acct "+p.AccountNumber[:5]), bodyFrame(p.AccountNumber[5:]+"\x00\xff"), endFrame(complete))
	if err != nil || resp.GetFindings() != 4 {
		t.Fatalf("%v findings, %v", resp.GetFindings(), err)
	}
	r := f.report(t)
	parts := map[string]model.Finding{}
	for _, x := range r.Findings {
		parts[x.Field] = x
	}
	if parts["given_name"].Evidence.Part != "url" || parts["email"].Evidence.Part != "header" || parts["account_number"].Evidence.Part != "body" {
		t.Errorf("parts: %+v", parts)
	}
	if e := parts["email"].Evidence; e.Excerpt != p.Email || e.Header != "Authorization" {
		t.Errorf("a header finding kept more than the value: %+v", e)
	}
	d := parts["email"].Destination
	if d.Host != "logs.example" || d.IP != "192.0.2.1" {
		t.Errorf("destination was not normalised: %+v", d)
	}
	if strings.Contains(parts["email"].Evidence.Path, "secret") {
		t.Error("the query string was stored")
	}
	if len(r.Unreadable) != 0 {
		t.Errorf("unexpected unreadable entries: %+v", r.Unreadable)
	}
}

func TestIncompleteCapturesKeepFindingsAndAreFlagged(t *testing.T) {
	tests := map[string][]*pb.SendCaptureRequest{
		"sensor says so":   {endFrame(pb.CaptureOutcome_CAPTURE_OUTCOME_TRUNCATED)},
		"no end frame":     {},
		"no outcome":       {endFrame(0)},
		"two start frames": {startFrame(&pb.CaptureStart{})},
		"oversized frame":  {bodyFrame(strings.Repeat("x", maxFrame+1))},
	}
	for name, rest := range tests {
		t.Run(name, func(t *testing.T) {
			f := start(t, nil, model.UnknownLocator{})
			frames := append([]*pb.SendCaptureRequest{startFrame(f.start()), bodyFrame(f.file.People[0].Email)}, rest...)
			_, err := f.send(t, frames...)
			if name == "sensor says so" || name == "no end frame" {
				wantCode(t, err, codes.OK)
			} else {
				wantCode(t, err, codes.InvalidArgument)
			}
			r := f.report(t)
			if len(r.Findings) != 1 || len(r.Unreadable) != 1 || r.Unreadable[0].Reason != "truncated" {
				t.Errorf("findings %d, unreadable %+v", len(r.Findings), r.Unreadable)
			}
		})
	}
}

func TestSensorDyingMidCaptureIsRecorded(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := f.SendCapture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(stream.Send(startFrame(f.start())), stream.Send(bodyFrame(f.file.People[0].Email))); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // let the frames arrive; a cancel can overtake them
	cancel()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := f.report(t)
		if len(r.Unreadable) == 1 && len(r.Findings) == 1 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the broken capture was lost: %+v", r)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCompressedBodyIsUnreadableForPlaintext(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	s := f.start()
	// The encoding is only in the earlier of two headers.
	s.Headers = []*pb.Header{{Name: "content-encoding", Value: []byte("gzip")}, {Name: "Content-Encoding", Value: []byte("identity")}}
	if _, err := f.send(t, startFrame(s), bodyFrame("..."), endFrame(complete)); err != nil {
		t.Fatal(err)
	}
	if r := f.report(t); len(r.Unreadable) != 1 || r.Unreadable[0].Reason != "not_decoded" || r.Verdict != model.Incomplete {
		t.Errorf("verdict %s, unreadable %+v", r.Verdict, r.Unreadable)
	}
}

func TestRejectedCaptures(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	for name, tt := range map[string]struct {
		change func(*pb.CaptureStart)
		code   codes.Code
	}{
		"other run":       {func(s *pb.CaptureStart) { s.RunId = "r000-00000000" }, codes.FailedPrecondition},
		"other namespace": {func(s *pb.CaptureStart) { s.Source.Namespace = "production" }, codes.PermissionDenied},
		"no source":       {func(s *pb.CaptureStart) { s.Source = nil }, codes.PermissionDenied},
		"bad ID":          {func(s *pb.CaptureStart) { s.CaptureId = "1" }, codes.InvalidArgument},
		"no destination":  {func(s *pb.CaptureStart) { s.Destination = nil }, codes.InvalidArgument},
		"no port":         {func(s *pb.CaptureStart) { s.Destination.Port = 0 }, codes.InvalidArgument},
		"bad IP":          {func(s *pb.CaptureStart) { s.Destination.Ip = "1.2.3" }, codes.InvalidArgument},
		"no time":         {func(s *pb.CaptureStart) { s.StartedAt = nil }, codes.InvalidArgument},
	} {
		s := f.start()
		tt.change(s)
		_, err := f.send(t, startFrame(s), endFrame(complete))
		if status.Code(err) != tt.code {
			t.Errorf("%s: got %v, want %v", name, err, tt.code)
		}
	}
	_, err := f.send(t, bodyFrame("x"))
	wantCode(t, err, codes.InvalidArgument)
	if r := f.report(t); r.Coverage.Captures != 0 {
		t.Errorf("%d rejected captures were stored", r.Coverage.Captures)
	}
	s := f.start()
	_, err = f.send(t, startFrame(s), endFrame(complete))
	wantCode(t, err, codes.OK)
	_, err = f.send(t, startFrame(s), endFrame(complete))
	wantCode(t, err, codes.AlreadyExists)
}

type brokenMatcher struct{}

func (brokenMatcher) Scan(_ context.Context, in match.Input) (match.Result, error) {
	if in.Part == match.Body {
		return match.Result{}, errors.New("broken")
	}
	return match.Result{}, nil
}

// The sensor must get an error, not hang, when the matcher stops reading.
func TestMatcherFailure(t *testing.T) {
	f := start(t, brokenMatcher{}, model.UnknownLocator{})
	frames := []*pb.SendCaptureRequest{startFrame(f.start())}
	for range 50 {
		frames = append(frames, bodyFrame(strings.Repeat("x", maxFrame)))
	}
	_, err := f.send(t, append(frames, endFrame(complete))...)
	wantCode(t, err, codes.Internal)
}

func TestConnections(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	send := func(route pb.Route, protocol string) error {
		_, err := f.ReportConnection(t.Context(), &pb.ReportConnectionRequest{
			ConnectionId: uuid.NewString(), RunId: f.file.RunID, Source: &pb.Source{Namespace: "bank", Workload: "api"},
			Destination: &pb.Destination{Ip: "203.0.113.9", Port: 443}, Protocol: protocol, Route: route, StartedAt: timestamppb.Now()})
		return err
	}
	for _, r := range []pb.Route{pb.Route_ROUTE_PROXY, pb.Route_ROUTE_CLUSTER, pb.Route_ROUTE_DIRECT} {
		if err := send(r, "tcp"); err != nil {
			t.Fatal(err)
		}
	}
	wantCode(t, send(pb.Route_ROUTE_UNSPECIFIED, "tcp"), codes.InvalidArgument)
	wantCode(t, send(pb.Route_ROUTE_DIRECT, "icmp"), codes.InvalidArgument)
	r := f.report(t)
	if r.Coverage.Connections != 3 || r.Coverage.DirectConnections != 1 {
		t.Errorf("coverage %+v", r.Coverage)
	}
	if len(r.Unreadable) != 1 || r.Unreadable[0].Reason != "bypassed_proxy" || r.Unreadable[0].Destination.IP != "203.0.113.9" {
		t.Errorf("unreadable %+v", r.Unreadable)
	}
}

func TestReportUnreadable(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	send := func(reason pb.UnreadableReason) error {
		_, err := f.ReportUnreadable(t.Context(), &pb.ReportUnreadableRequest{
			UnreadableId: uuid.NewString(), RunId: f.file.RunID, Source: &pb.Source{Namespace: "bank"},
			Destination: &pb.Destination{Host: "pinned.example", Port: 443}, Reason: reason, SeenAt: timestamppb.Now()})
		return err
	}
	wantCode(t, send(pb.UnreadableReason_UNREADABLE_REASON_TLS_NOT_INTERCEPTED), codes.OK)
	wantCode(t, send(pb.UnreadableReason_UNREADABLE_REASON_BYPASSED_PROXY), codes.InvalidArgument)
	if r := f.report(t); len(r.Unreadable) != 1 || r.Unreadable[0].Reason != "tls_not_intercepted" {
		t.Errorf("unreadable %+v", r.Unreadable)
	}
}

func TestLocationsAreLookedUpOnceAndChecked(t *testing.T) {
	var calls atomic.Int32
	toronto := model.Location{Vendor: "Example Logs", Country: "CA", Region: "Ontario",
		LeftQuebec: model.Fact{Answer: model.Yes, Grade: model.Likely}, LeftCanada: model.Fact{Answer: model.No, Grade: model.Likely},
		Evidence: []model.LocationEvidence{{Method: model.MethodIPDatabase, Detail: "test"}}}
	impossible := toronto
	impossible.LeftQuebec.Answer, impossible.LeftCanada.Answer = model.No, model.Yes

	for name, tt := range map[string]struct {
		loc  model.Location
		err  error
		want model.Answer // left_quebec
	}{
		"good":       {toronto, nil, model.Yes},
		"error":      {toronto, errors.New("no database"), model.UnknownAnswer},
		"impossible": {impossible, nil, model.UnknownAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			calls.Store(0)
			f := start(t, nil, locatorFunc(func() (model.Location, error) { calls.Add(1); return tt.loc, tt.err }))
			for range 3 {
				if _, err := f.send(t, startFrame(f.start()), bodyFrame(f.file.People[0].Email), endFrame(complete)); err != nil {
					t.Fatal(err)
				}
			}
			d := f.report(t).Findings[0].Destination
			if d.Location.LeftQuebec.Answer != tt.want || calls.Load() != 1 {
				t.Errorf("left_quebec %q after %d lookups", d.Location.LeftQuebec.Answer, calls.Load())
			}
			if name == "good" && (d.Vendor != "Example Logs" || d.Location.LeftCanada.Answer != model.No) {
				t.Errorf("destination %+v", d)
			}
		})
	}
}

func TestSensorsAndReport(t *testing.T) {
	f := start(t, nil, model.UnknownLocator{})
	report := func(kind pb.SensorKind, namespace string) error {
		r, err := f.ReportSensor(t.Context(), &pb.ReportSensorRequest{Kind: kind, Instance: "a", Namespace: namespace})
		if err == nil && r.GetRunId() != f.file.RunID {
			t.Errorf("run ID %q", r.GetRunId())
		}
		return err
	}
	wantCode(t, report(pb.SensorKind_SENSOR_KIND_PROXY, "production"), codes.PermissionDenied)
	wantCode(t, report(pb.SensorKind_SENSOR_KIND_UNSPECIFIED, "bank"), codes.InvalidArgument)
	wantCode(t, report(pb.SensorKind_SENSOR_KIND_PROXY, "bank"), codes.OK)
	select {
	case <-f.server.Ready():
		t.Error("ready without an eBPF sensor")
	default:
	}
	for range 2 { // a heartbeat must not close the channel again
		wantCode(t, report(pb.SensorKind_SENSOR_KIND_EBPF, "bank"), codes.OK)
	}
	<-f.server.Ready()

	resp, err := f.reports.GetReport(t.Context(), &pb.GetReportRequest{RunId: f.file.RunID})
	if err != nil {
		t.Fatal(err)
	}
	var r model.Report
	dec := json.NewDecoder(bytes.NewReader(resp.GetReportJson()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil || r.Schema != model.ReportSchema || r.Coverage.EBPFSensors != 1 {
		t.Errorf("report %+v, %v", r, err)
	}
	_, err = f.reports.GetReport(t.Context(), &pb.GetReportRequest{RunId: "r000-00000000"})
	wantCode(t, err, codes.FailedPrecondition)
}
