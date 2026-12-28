package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/dbtest"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/model"
	"github.com/vtalla-hq/borderline/internal/mtls"
	"github.com/vtalla-hq/borderline/internal/people"
)

// TestMain lets the test binary double as the drive command. In that mode it plays both
// the app under test and the two sensors, talking to the collector over real gRPC.
func TestMain(m *testing.M) {
	if mode := os.Getenv("E2E_DRIVE"); mode != "" {
		if err := drive(mode); err != nil {
			fmt.Fprintln(os.Stderr, "drive:", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func drive(mode string) error {
	if mode == "fail" {
		return errors.New("told to fail")
	}
	ctx := context.Background()
	// E2E_PEOPLE plays a batch job that still holds an earlier run's customers.
	path := os.Getenv("E2E_PEOPLE")
	if path == "" {
		path = os.Getenv("BORDERLINE_PEOPLE_FILE")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file people.File
	if err := json.Unmarshal(raw, &file); err != nil {
		return err
	}
	addr := os.Getenv("BORDERLINE_COLLECTOR")
	creds, err := mtls.Client(addr, mtls.Files{})
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(creds))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	c := pb.NewCollectorServiceClient(conn)

	var runID string
	for _, kind := range []pb.SensorKind{pb.SensorKind_SENSOR_KIND_PROXY, pb.SensorKind_SENSOR_KIND_EBPF} {
		r, err := c.ReportSensor(ctx, &pb.ReportSensorRequest{Kind: kind, Instance: "sensor-0", Namespace: "bank-test"})
		if err != nil {
			return err
		}
		runID = r.GetRunId()
	}
	if want := os.Getenv("BORDERLINE_RUN_ID"); runID != want {
		return fmt.Errorf("run ID %q, but the environment says %q", runID, want)
	}

	body := `{"message":"nothing personal"}`
	if mode != "clean" {
		body = fmt.Sprintf(`{"message":"branch near %s?"}`, file.People[0].PostalCode)
	}
	if mode == "nested" {
		body = fmt.Sprintf(`{"payload":%q}`, base64.StdEncoding.EncodeToString([]byte(body)))
	}
	src := &pb.Source{Namespace: "bank-test", Workload: "support-bot", Pod: "support-bot-0", Ip: "10.0.0.5"}
	stream, err := c.SendCapture(ctx)
	if err != nil {
		return err
	}
	for _, f := range []*pb.SendCaptureRequest{
		{Frame: &pb.SendCaptureRequest_Start{Start: &pb.CaptureStart{
			CaptureId: uuid.NewString(), RunId: runID, Source: src, Method: "POST", Url: []byte("https://ai.vendor.example/v1/chat"),
			Destination: &pb.Destination{Host: "ai.vendor.example", Ip: "192.0.2.10", Port: 443}, StartedAt: timestamppb.Now()}}},
		{Frame: &pb.SendCaptureRequest_Body{Body: []byte(body)}},
		{Frame: &pb.SendCaptureRequest_End{End: &pb.CaptureEnd{Outcome: pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE}}},
	} {
		if err := stream.Send(f); err != nil {
			return err
		}
	}
	if _, err := stream.CloseAndRecv(); err != nil {
		return err
	}
	if mode == "bypass" {
		_, err = c.ReportConnection(ctx, &pb.ReportConnectionRequest{ConnectionId: uuid.NewString(), RunId: runID, Source: src,
			Destination: &pb.Destination{Ip: "203.0.113.30", Port: 443}, Protocol: "tcp", Route: pb.Route_ROUTE_DIRECT, StartedAt: timestamppb.Now()})
	}
	return err
}

type namespace map[string]string

func (n namespace) Labels(context.Context, string) (map[string]string, error) { return n, nil }

// borderline runs the program with a fake cluster that has one namespace.
func borderline(t *testing.T, labels namespace, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	a := app{&out, &errs, func(string) (guard.NamespaceReader, error) { return labels, nil }}
	code = a.main(t.Context(), args)
	return code, out.String(), errs.String()
}

var labelled = namespace{guard.Label: guard.Value}

type e2e struct{ dir, url string }

func (e e2e) path(name string) string { return filepath.Join(e.dir, name) }

func (e e2e) run(t *testing.T, mode string, extra ...string) (int, model.Report) {
	t.Helper()
	t.Setenv("E2E_DRIVE", mode)
	args := append([]string{"run", "--namespace", "bank-test", "--database-url", e.url, "--listen", "127.0.0.1:0", "--people", "2",
		"--people-out", e.path("people.json"), "--report-out", e.path("report.json"), "--summary-out", e.path("summary.json"),
		"--sensor-timeout", "1ms", "--settle", "1ms"}, extra...)
	code, _, stderr := borderline(t, labelled, append(args, "--", os.Args[0])...)
	t.Logf("exit %d\n%s", code, stderr)
	raw, err := os.ReadFile(e.path("report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var r model.Report
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return code, r
}

// The main path: a captured request goes in over gRPC, the planted value is matched, the
// finding is stored in PostgreSQL, and a JSON report comes out.
func TestEndToEnd(t *testing.T) {
	e := e2e{t.TempDir(), dbtest.URL(t)}
	code, r := e.run(t, "leak", "--check")
	if code != exitNewLeak {
		t.Errorf("exit %d, want %d", code, exitNewLeak)
	}
	if r.Verdict != model.LeaksFound || len(r.Leaks) != 1 || len(r.Findings) != 1 || len(r.IncompleteReasons) != 0 {
		t.Fatalf("report %+v", r)
	}
	raw, err := os.ReadFile(e.path("people.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file people.File
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	f, planted := r.Findings[0], file.People[0].PostalCode
	if f.Field != "postal_code" || f.Marker != (model.Marker{RunID: file.RunID, PersonID: "p01", Value: planted}) {
		t.Errorf("finding names the wrong value: %+v", f)
	}
	if f.Source.Workload != "support-bot" || f.Destination.Host != "ai.vendor.example" || f.Evidence.Part != "body" ||
		!strings.Contains(f.Evidence.Excerpt, "near "+planted) {
		t.Errorf("evidence is wrong: %+v", f)
	}
	if l := f.Destination.Location; l.LeftQuebec.Answer != model.UnknownAnswer || l.LeftCanada.Answer != model.UnknownAnswer {
		t.Errorf("a location was claimed without evidence: %+v", l)
	}

	// The same report comes back out of the database, now with the leak accepted.
	baseline := e.path("baseline.json")
	accepted := fmt.Sprintf(`{"schema":"borderline.baseline/v1","fingerprints":[%q]}`, r.Leaks[0].Fingerprint)
	if err := os.WriteFile(baseline, []byte(accepted), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := borderline(t, nil, "report", "--run", file.RunID, "--database-url", e.url, "--baseline", baseline, "--check")
	var again model.Report
	if err := json.Unmarshal([]byte(stdout), &again); err != nil || code != exitOK {
		t.Fatalf("exit %d, %v\n%s", code, err, stderr)
	}
	if len(again.Findings) != 1 || again.Findings[0].ID != f.ID || again.Leaks[0].New {
		t.Errorf("stored report differs: %+v", again)
	}

	// A later run sees the same leak, with the earlier run's customer.
	old := e.path("old-people.json")
	if err := os.WriteFile(old, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("E2E_PEOPLE", old)
	code, late := e.run(t, "leak", "--check", "--baseline", baseline)
	if code != exitOK || len(late.Findings) != 1 {
		t.Fatalf("exit %d, %d findings", code, len(late.Findings))
	}
	if late.Run.ID == file.RunID || late.Findings[0].Marker.RunID != file.RunID {
		t.Errorf("a late value was not traced to run %s: %+v", file.RunID, late.Findings[0].Marker)
	}
}

func TestRunOutcomes(t *testing.T) {
	e := e2e{t.TempDir(), dbtest.URL(t)}
	if code, r := e.run(t, "clean", "--check"); code != exitOK || r.Verdict != model.NoLeaksObserved {
		t.Errorf("clean: exit %d, %s, %q", code, r.Verdict, r.IncompleteReasons)
	}
	code, r := e.run(t, "bypass", "--check")
	if code != exitNewLeak || len(r.Unreadable) != 1 || len(r.IncompleteReasons) != 1 {
		t.Errorf("bypass: exit %d, unreadable %+v", code, r.Unreadable)
	}
	if code, r := e.run(t, "nested", "--check", "--matcher", "plaintext"); code != exitOK || len(r.Findings) != 0 {
		t.Errorf("nested, plain-text search: exit %d, findings %+v", code, r.Findings)
	}
	if code, r := e.run(t, "nested", "--check"); code != exitNewLeak || len(r.Findings) != 1 || !slices.Equal(r.Findings[0].Evidence.Steps, []string{"base64"}) {
		t.Errorf("nested, decoder: exit %d, findings %+v", code, r.Findings)
	}
	if code, r := e.run(t, "fail"); code != exitError || r.Run.Status != "failed" || r.Verdict != model.Incomplete {
		t.Errorf("failed command: exit %d, %s, %s", code, r.Run.Status, r.Verdict)
	}
	var s model.Summary
	raw, err := os.ReadFile(e.path("summary.json"))
	if err != nil || json.Unmarshal(raw, &s) != nil || s.Schema != model.SummarySchema || s.RunID != r.Run.ID && s.RunID == "" {
		t.Errorf("summary %s, %v", raw, err)
	}
}

func TestRunWithoutSensorsIsIncomplete(t *testing.T) {
	dir := t.TempDir()
	code, _, stderr := borderline(t, labelled, "run", "--namespace", "bank-test", "--database-url", dbtest.URL(t), "--listen", "127.0.0.1:0",
		"--people-out", filepath.Join(dir, "p.json"), "--report-out", filepath.Join(dir, "r.json"),
		"--sensor-timeout", "1ms", "--settle", "1ms", "--duration", "1ms", "--check")
	if code != exitIncomplete {
		t.Errorf("exit %d, want %d\n%s", code, exitIncomplete, stderr)
	}
}

// Refusal must come before anything else happens: no database, no files.
func TestRunRefusesUnlabelledNamespace(t *testing.T) {
	for name, labels := range map[string]namespace{"none": nil, "false": {guard.Label: "false"}} {
		peopleFile := filepath.Join(t.TempDir(), "people.json")
		code, _, stderr := borderline(t, labels, "run", "--namespace", "production", "--people-out", peopleFile,
			"--database-url", "postgres://nobody@127.0.0.1:1/none", "--matcher", "decoder")
		if code != exitRefused || !strings.Contains(stderr, guard.Label+"=true") {
			t.Errorf("%s: exit %d, %q", name, code, stderr)
		}
		if _, err := os.Stat(peopleFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: a people file was written before the guard ran", name)
		}
	}
}

func TestRunRefusesWithoutACluster(t *testing.T) {
	var out, errs bytes.Buffer
	missing := filepath.Join(t.TempDir(), "none")
	a := app{&out, &errs, guard.FromKubeconfig}
	if code := a.main(t.Context(), []string{"run", "--namespace", "bank-test", "--kubeconfig", missing}); code != exitRefused {
		t.Errorf("exit %d: %s", code, errs.String())
	}
}

// Without a database a run stops at opening it, which comes after making the matcher.
func TestRunAcceptsTheDecoder(t *testing.T) {
	t.Setenv("BORDERLINE_DATABASE_URL", "")
	code, _, stderr := borderline(t, labelled, "run", "--namespace", "bank-test", "--matcher", "decoder")
	if code != exitUsage || !strings.Contains(stderr, "BORDERLINE_DATABASE_URL") {
		t.Errorf("exit %d, %q", code, stderr)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Setenv("BORDERLINE_DATABASE_URL", "")
	for _, args := range [][]string{
		{}, {"scan"}, {"run"}, {"run", "--nope"}, {"run", "--namespace", "x", "--people", "21"},
		{"run", "--namespace", "x", "--matcher", "grep"}, {"run", "--namespace", "x", "--duration", "1s", "--", "true"},
		{"run", "--namespace", "x"}, {"report"}, {"report", "--run", "r000-00000000"},
		{"report", "--run", "r000-00000000", "--format", "docx"}, {"people", "--count", "0"}, {"people", "--run-id", "x"}, {"people", "extra"},
	} {
		if code, _, stderr := borderline(t, labelled, args...); code != exitUsage || stderr == "" {
			t.Errorf("%q: exit %d, %q", args, code, stderr)
		}
	}
	code, _, stderr := borderline(t, labelled, "run", "--namespace", "x", "--listen", "0.0.0.0:7443")
	if code != exitError || !strings.Contains(stderr, "mutual TLS") {
		t.Errorf("open address without TLS: exit %d, %q", code, stderr)
	}
}

func TestPeopleCommand(t *testing.T) {
	code, stdout, _ := borderline(t, nil, "people", "--count", "3")
	var f people.File
	if err := json.Unmarshal([]byte(stdout), &f); err != nil || code != exitOK || len(f.People) != 3 || f.Notice != people.Notice {
		t.Errorf("exit %d, %v: %s", code, err, stdout)
	}
	path := filepath.Join(t.TempDir(), "p.json")
	if code, _, _ := borderline(t, nil, "people", "--run-id", "r042-9f3ac1d2", "--count", "2", "--out", path); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	got, err := os.ReadFile(path)
	want, _ := os.ReadFile(filepath.Join("..", "..", "docs", "examples", "people.json"))
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("does not match the example file (%v)", err)
	}
}
