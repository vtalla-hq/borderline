package sensor_test

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

const proxyKind = pb.SensorKind_SENSOR_KIND_PROXY

func start() *pb.CaptureStart {
	return &pb.CaptureStart{Method: "POST", Url: []byte("https://a.example/x")}
}

func registered(t *testing.T, c *sensortest.Collector) *sensor.Link {
	t.Helper()
	l := c.Link(t, "bank", proxyKind)
	if err := l.Register(t.Context()); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestNothingWorksWithoutAPass(t *testing.T) {
	if _, err := sensor.NewLink(guard.Pass{}, nil, proxyKind, "x"); !errors.Is(err, guard.ErrRefused) {
		t.Errorf("NewLink: %v", err)
	}
	if _, err := sensor.NewPods(t.Context(), guard.Pass{}, fake.NewClientset()); !errors.Is(err, guard.ErrRefused) {
		t.Errorf("NewPods: %v", err)
	}
}

func TestRunChecksTheGuardBeforeAnythingElse(t *testing.T) {
	for name, labels := range map[string]sensortest.Labels{"no label": {}, "wrong value": {guard.Label: "yes"}} {
		t.Run(name, func(t *testing.T) {
			cluster := sensor.Cluster{
				Namespaces: func(string) (guard.NamespaceReader, error) { return labels, nil },
				Client: func(string) (kubernetes.Interface, error) {
					t.Error("went on after the refusal")
					return nil, errors.New("unused")
				},
			}
			err := sensor.Run(t.Context(), sensor.Options{Namespace: "bank", Collector: "127.0.0.1:1"}, cluster, proxyKind,
				func(context.Context, sensor.Session) error { t.Error("body ran"); return nil })
			if sensor.ExitCode(err) != 3 {
				t.Errorf("exit code %d for %v, want 3", sensor.ExitCode(err), err)
			}
		})
	}
}

func TestRunNeedsTLSOffTheMachine(t *testing.T) {
	cluster := sensor.Cluster{
		Namespaces: func(string) (guard.NamespaceReader, error) { return sensortest.Labelled, nil },
		Client:     func(string) (kubernetes.Interface, error) { return fake.NewClientset(), nil },
	}
	err := sensor.Run(t.Context(), sensor.Options{Namespace: "bank", Collector: "10.0.0.1:7443"}, cluster, proxyKind,
		func(context.Context, sensor.Session) error { t.Error("body ran"); return nil })
	if err == nil || !strings.Contains(err.Error(), "mutual TLS") {
		t.Errorf("got %v", err)
	}
}

func TestBadFlags(t *testing.T) {
	for _, args := range [][]string{{}, {"--namespace", "bank", "extra"}, {"--nope"}} {
		var o sensor.Options
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		o.Add(fs)
		if err := o.Parse(fs, args); sensor.ExitCode(err) != 2 {
			t.Errorf("%q: got %v, want exit code 2", args, err)
		}
	}
}

func TestCaptureArrivesWhole(t *testing.T) {
	c := sensortest.Start(t)
	l := registered(t, c)
	body := bytes.Repeat([]byte("0123456789"), 30000) // needs several frames
	capture := l.Capture(start())
	capture.Write(body)
	capture.End("")
	got := sensortest.Wait(t, c.Captures, 1)[0]
	if !bytes.Equal(got.Body, body) || got.End.GetOutcome() != pb.CaptureOutcome_CAPTURE_OUTCOME_COMPLETE {
		t.Errorf("got %d bytes, end %v", got.Size, got.End)
	}
	if got.Start.GetRunId() != "r001-00000001" || len(got.Start.GetCaptureId()) != 36 {
		t.Errorf("start %v", got.Start)
	}
}

func TestSlowCollectorTruncatesInsteadOfBlocking(t *testing.T) {
	c := sensortest.Start(t)
	l := registered(t, c)
	l.Stall = 100 * time.Millisecond
	c.Freeze()
	capture := l.Capture(start())
	begun := time.Now()
	for range 200 {
		capture.Write(make([]byte, 65536))
	}
	capture.End("")
	if d := time.Since(begun); d > 5*time.Second {
		t.Errorf("writing took %v", d)
	}
	c.Thaw()
	got := sensortest.Wait(t, c.Captures, 1)[0]
	if got.End.GetOutcome() != pb.CaptureOutcome_CAPTURE_OUTCOME_TRUNCATED || got.Size >= 200*65536 {
		t.Errorf("got %d bytes and %v, want a truncated capture", got.Size, got.End)
	}
}

func TestDeadCollectorIsCounted(t *testing.T) {
	c := sensortest.Start(t)
	l := registered(t, c)
	l.Finish = 200 * time.Millisecond
	c.Freeze()
	l.Capture(start()).End("")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	l.Wait(ctx)
	if ctx.Err() != nil || l.Dropped() != 1 {
		t.Errorf("dropped %d, want 1 (%v)", l.Dropped(), ctx.Err())
	}
}

func TestNewRunStartsCountingAgain(t *testing.T) {
	c := sensortest.Start(t)
	l := registered(t, c)
	l.Drop(7)
	c.SetRun("r002-00000002")
	// This call names the old run, so the link has to find the new one and try again.
	l.Unreadable(&pb.Source{}, &pb.Destination{}, pb.UnreadableReason_UNREADABLE_REASON_UNSUPPORTED_PROTOCOL, "x")
	got := sensortest.Wait(t, c.Unreadable, 1)[0]
	if got.GetRunId() != "r002-00000002" {
		t.Errorf("run %s", got.GetRunId())
	}
	if l.Dropped() != 0 {
		t.Errorf("the old run's %d losses were carried over", l.Dropped())
	}
	for _, b := range c.Beats() {
		if b.GetDroppedEvents() == 7 {
			t.Error("the new run was told about the old run's losses")
		}
	}
}

func TestLossesAreReported(t *testing.T) {
	c := sensortest.Start(t)
	l := registered(t, c)
	l.Drop(3)
	if err := l.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	beats := c.Beats()
	if last := beats[len(beats)-1]; last.GetDroppedEvents() != 3 {
		t.Errorf("last report says %d, want 3", last.GetDroppedEvents())
	}
}

func owned(name, kind, owner string, ip string, labels map[string]string) *corev1.Pod {
	yes := true
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "bank", Labels: labels}}
	if kind != "" {
		p.OwnerReferences = []metav1.OwnerReference{{Kind: kind, Name: owner, Controller: &yes}}
	}
	p.Status = corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}}
	return p
}

func TestPodLookup(t *testing.T) {
	yes := true
	hash := map[string]string{"pod-template-hash": "5d4f"}
	finished := owned("old", "", "", "10.0.0.1", nil)
	finished.Status.Phase = corev1.PodSucceeded
	host := owned("host", "", "", "192.168.0.1", nil)
	host.Spec.HostNetwork = true
	other := owned("other", "", "", "10.0.0.99", nil)
	other.Namespace = "elsewhere"
	kube := fake.NewClientset(finished, host, other,
		owned("web-5d4f-abc", "ReplicaSet", "web-5d4f", "10.0.0.1", hash),
		owned("db-0", "StatefulSet", "db", "10.0.0.2", nil),
		owned("nightly-1-x", "Job", "nightly-1", "10.0.0.3", nil),
		owned("seed-x", "Job", "seed", "10.0.0.4", nil),
		owned("bare", "", "", "fd00::5", nil),
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "nightly-1", Namespace: "bank",
			OwnerReferences: []metav1.OwnerReference{{Kind: "CronJob", Name: "nightly", Controller: &yes}}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "seed", Namespace: "bank"}})
	pods, err := sensor.NewPods(t.Context(), sensortest.Pass(t, "bank"), kube)
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string][2]string{
		"10.0.0.1":        {"web-5d4f-abc", "web"},
		"::ffff:10.0.0.2": {"db-0", "db"},
		"10.0.0.3":        {"nightly-1-x", "nightly"},
		"10.0.0.4":        {"seed-x", "seed"},
		"fd00::5":         {"bare", ""},
	} {
		got, ok := pods.SourceByIP(t.Context(), netip.MustParseAddr(ip))
		if !ok || got.GetPod() != want[0] || got.GetWorkload() != want[1] || got.GetNamespace() != "bank" {
			t.Errorf("%s: got %v, want %v", ip, got, want)
		}
	}
	for _, ip := range []string{"10.0.0.99", "192.168.0.1", "10.9.9.9"} {
		if got, ok := pods.SourceByIP(t.Context(), netip.MustParseAddr(ip)); ok {
			t.Errorf("%s was taken for %v", ip, got)
		}
	}
}
