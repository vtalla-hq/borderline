package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/vtalla-hq/borderline/operator/api/v1alpha1"
)

const (
	home   = "borderline-system"
	result = `{"schema":"borderline.summary/v1","run_id":"r042-9f3ac1d2","verdict":"leaks_found","leaks":3,"new_leaks":1,"unreadable":2}`
)

func namespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
}

var labelled = namespace("bank-test", map[string]string{testLabel: "true"})

func residencyTest(name string) *v1alpha1.ResidencyTest {
	return &v1alpha1.ResidencyTest{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: home, UID: types.UID("uid-" + name)},
		Spec: v1alpha1.ResidencyTestSpec{TargetNamespace: "bank-test", People: 5, Matcher: "plaintext", TimeoutMinutes: 30,
			Driver: &v1alpha1.Driver{Command: []string{"./drive.sh", "--fast"}}},
	}
}

type env struct {
	*testing.T
	r *Reconciler
}

func setup(t *testing.T, funcs interceptor.Funcs, objects ...client.Object) env {
	t.Helper()
	s := runtime.NewScheme()
	if err := errors.Join(clientgoscheme.AddToScheme(s), v1alpha1.AddToScheme(s)); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(objects...).
		WithStatusSubresource(&v1alpha1.ResidencyTest{}, &batchv1.Job{}).WithInterceptorFuncs(funcs).Build()
	return env{t, &Reconciler{Client: c, Config: Config{Image: "borderline:dev", ServiceAccount: "borderline-collector",
		DatabaseSecret: "borderline-database", TLSSecret: "borderline-collector-tls"}}}
}

func (e env) reconcile(name string) (*v1alpha1.ResidencyTest, ctrl.Result, error) {
	e.Helper()
	key := client.ObjectKey{Namespace: home, Name: name}
	res, err := e.r.Reconcile(e.Context(), ctrl.Request{NamespacedName: key})
	var t v1alpha1.ResidencyTest
	if err := e.r.Get(e.Context(), key, &t); err != nil {
		e.Fatal(err)
	}
	return &t, res, err
}

func (e env) jobs() []batchv1.Job {
	e.Helper()
	var l batchv1.JobList
	if err := e.r.List(e.Context(), &l); err != nil {
		e.Fatal(err)
	}
	return l.Items
}

// end plays the Job controller and the kubelet.
func (e env) end(name string, terminated *corev1.ContainerStateTerminated) {
	e.Helper()
	var job batchv1.Job
	if err := e.r.Get(e.Context(), client.ObjectKey{Namespace: home, Name: name}, &job); err != nil {
		e.Fatal(err)
	}
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded", Message: "too slow"}}
	if err := e.r.Status().Update(e.Context(), &job); err != nil {
		e.Fatal(err)
	}
	if terminated == nil {
		return
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-x", Namespace: home, Labels: map[string]string{batchv1.JobNameLabel: name}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: containerName, State: corev1.ContainerState{Terminated: terminated}}}}}
	if err := e.r.Create(e.Context(), pod); err != nil {
		e.Fatal(err)
	}
}

func reason(t *v1alpha1.ResidencyTest) string {
	if c := meta.FindStatusCondition(t.Status.Conditions, v1alpha1.ConditionFinished); c != nil {
		return c.Reason
	}
	return ""
}

func TestRefusesNamespacesWithoutTheLabel(t *testing.T) {
	for name, ns := range map[string]*corev1.Namespace{
		"no label":        namespace("bank-test", nil),
		"value false":     namespace("bank-test", map[string]string{testLabel: "false"}),
		"value True":      namespace("bank-test", map[string]string{testLabel: "True"}),
		"other namespace": namespace("elsewhere", map[string]string{testLabel: "true"}),
	} {
		e := setup(t, interceptor.Funcs{}, ns, residencyTest("one"))
		got, _, err := e.reconcile("one")
		if err != nil || got.Status.Phase != v1alpha1.Refused || reason(got) != "Refused" || len(e.jobs()) != 0 {
			t.Errorf("%s: %v, status %+v, %d jobs", name, err, got.Status, len(e.jobs()))
		}
		// The operator must never set the label itself.
		var after corev1.Namespace
		if err := e.r.Get(t.Context(), client.ObjectKeyFromObject(ns), &after); err != nil || after.Labels[testLabel] != ns.Labels[testLabel] {
			t.Errorf("%s: the label changed to %q (%v)", name, after.Labels[testLabel], err)
		}
	}
}

func TestNamespaceReadErrors(t *testing.T) {
	failWith := func(err error) interceptor.Funcs {
		return interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			if _, ok := o.(*corev1.Namespace); ok {
				return err
			}
			return c.Get(ctx, key, o, opts...)
		}}
	}
	e := setup(t, failWith(apierrors.NewForbidden(corev1.Resource("namespaces"), "bank-test", nil)), residencyTest("one"))
	if got, _, err := e.reconcile("one"); err != nil || got.Status.Phase != v1alpha1.Refused {
		t.Errorf("forbidden: %v, %+v", err, got.Status)
	}
	e = setup(t, failWith(errors.New("connection refused")), residencyTest("one"))
	if got, _, err := e.reconcile("one"); err == nil || reason(got) != "" || len(e.jobs()) != 0 {
		t.Errorf("an outage must be retried without starting a Job: %v, %+v, %d jobs", err, got.Status, len(e.jobs()))
	}
}

func TestOutcomes(t *testing.T) {
	for _, c := range []struct {
		name    string
		end     *corev1.ContainerStateTerminated
		phase   v1alpha1.Phase
		reason  string
		message string
	}{
		{"accepted leaks", &corev1.ContainerStateTerminated{ExitCode: 0, Message: result}, v1alpha1.Finished, "NoNewLeaks", "not proof of safety"},
		{"new leak", &corev1.ContainerStateTerminated{ExitCode: 4, Message: result}, v1alpha1.Finished, "NewLeaks", "not in the baseline"},
		{"incomplete", &corev1.ContainerStateTerminated{ExitCode: 5, Message: result}, v1alpha1.Finished, "Incomplete", "not checked"},
		{"refused in the Job", &corev1.ContainerStateTerminated{ExitCode: 3, Message: "refused by the safety guard: x"}, v1alpha1.Refused, "Refused", "safety guard"},
		{"error", &corev1.ContainerStateTerminated{ExitCode: 1, Message: "no database"}, v1alpha1.Error, "Error", "no database"},
		{"no summary", &corev1.ContainerStateTerminated{ExitCode: 0}, v1alpha1.Error, "Error", "not readable"},
		{"wrong schema", &corev1.ContainerStateTerminated{ExitCode: 0, Message: "{}"}, v1alpha1.Error, "Error", "unknown schema"},
		{"killed", &corev1.ContainerStateTerminated{ExitCode: 137}, v1alpha1.Error, "Error", ""},
		{"no pod left", nil, v1alpha1.Error, "Error", "DeadlineExceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t, interceptor.Funcs{}, labelled.DeepCopy(), residencyTest("one"))
			got, _, err := e.reconcile("one")
			if err != nil || got.Status.Phase != v1alpha1.Running || got.Status.StartedAt == nil {
				t.Fatalf("start: %v, %+v", err, got.Status)
			}
			if got, _, err = e.reconcile("one"); err != nil || got.Status.Phase != v1alpha1.Running {
				t.Fatalf("while running: %v, %+v", err, got.Status)
			}
			e.end("one", c.end)
			got, _, err = e.reconcile("one")
			if err != nil || got.Status.Phase != c.phase || reason(got) != c.reason || got.Status.FinishedAt == nil || !strings.Contains(got.Status.Message, c.message) {
				t.Errorf("%v, %+v", err, got.Status)
			}
			if c.end != nil && c.end.Message == result {
				if s := got.Status; s.RunID != "r042-9f3ac1d2" || s.Verdict != "leaks_found" || *s.Leaks != 3 || *s.NewLeaks != 1 || *s.Unreadable != 2 || *s.ExitCode != c.end.ExitCode {
					t.Errorf("summary not copied: %+v", s)
				}
			} else if got.Status.Verdict != "" || got.Status.Leaks != nil {
				t.Errorf("a verdict without a summary: %+v", got.Status)
			}
		})
	}
}

func TestJobDeleted(t *testing.T) {
	e := setup(t, interceptor.Funcs{}, labelled.DeepCopy(), residencyTest("one"))
	if _, _, err := e.reconcile("one"); err != nil {
		t.Fatal(err)
	}
	job := e.jobs()[0]
	if err := e.r.Delete(t.Context(), &job); err != nil {
		t.Fatal(err)
	}
	got, _, err := e.reconcile("one")
	if err != nil || got.Status.Phase != v1alpha1.Error {
		t.Errorf("%v, %+v", err, got.Status)
	}
	// A finished test stays finished; it must not start another Job.
	if _, _, err = e.reconcile("one"); err != nil || len(e.jobs()) != 0 {
		t.Errorf("%v, %d jobs", err, len(e.jobs()))
	}
}

func TestOneRunAtATime(t *testing.T) {
	e := setup(t, interceptor.Funcs{}, labelled.DeepCopy(), residencyTest("one"), residencyTest("two"))
	if _, _, err := e.reconcile("one"); err != nil {
		t.Fatal(err)
	}
	got, res, err := e.reconcile("two")
	if err != nil || got.Status.Phase != v1alpha1.Pending || res.RequeueAfter == 0 || len(e.jobs()) != 1 {
		t.Fatalf("%v, %+v, %+v, %d jobs", err, got.Status, res, len(e.jobs()))
	}
	e.end("one", &corev1.ContainerStateTerminated{Message: result})
	if got, _, err = e.reconcile("two"); err != nil || got.Status.Phase != v1alpha1.Running || got.Status.Message != "" || len(e.jobs()) != 2 {
		t.Errorf("%v, %+v, %d jobs", err, got.Status, len(e.jobs()))
	}
}

// The operator may stop after creating the Job and before saving that it did.
func TestAdoptsItsOwnJobButNoOther(t *testing.T) {
	e := setup(t, interceptor.Funcs{}, labelled.DeepCopy(), residencyTest("one"))
	got, _, err := e.reconcile("one")
	if err != nil {
		t.Fatal(err)
	}
	got.Status = v1alpha1.ResidencyTestStatus{}
	if err := e.r.Status().Update(t.Context(), got); err != nil {
		t.Fatal(err)
	}
	if got, _, err = e.reconcile("one"); err != nil || got.Status.Phase != v1alpha1.Running || len(e.jobs()) != 1 {
		t.Errorf("own Job: %v, %+v", err, got.Status)
	}

	stranger := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "two", Namespace: home}}
	e = setup(t, interceptor.Funcs{}, labelled.DeepCopy(), residencyTest("two"), stranger)
	if got, _, err = e.reconcile("two"); err != nil || got.Status.Phase != v1alpha1.Pending || got.Status.JobName != "" {
		t.Errorf("someone else's Job: %v, %+v", err, got.Status)
	}
}

func TestJob(t *testing.T) {
	config := setup(t, interceptor.Funcs{}).r.Config
	rt := residencyTest("one")
	rt.Spec.Driver.Image = "my-driver:1"
	rt.Spec.Driver.Env = []v1alpha1.EnvVar{{Name: "WEB_URL", Value: "http://web"}, {Name: "BORDERLINE_DATABASE_URL", Value: "postgres://elsewhere"}}
	rt.Spec.Baseline = &corev1.LocalObjectReference{Name: "accepted"}
	job := config.job(rt)
	pod := job.Spec.Template.Spec
	main := pod.Containers[0]

	line := strings.Join(main.Command, " ")
	for _, want := range []string{installed + " run --namespace bank-test ", "--check", "--summary-out /dev/termination-log", "--tls-client-ca /etc/borderline/tls/ca.crt",
		"--baseline /etc/borderline/baseline/baseline.json -- ./drive.sh --fast"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q is not in %q", want, line)
		}
	}
	if main.Image != "my-driver:1" || len(pod.InitContainers) != 1 || pod.InitContainers[0].Image != "borderline:dev" {
		t.Errorf("the driver image does not get the borderline binary: %+v", pod)
	}
	if last := main.Env[len(main.Env)-1]; last.Name != "BORDERLINE_DATABASE_URL" || last.ValueFrom == nil {
		t.Errorf("a driver variable replaces the database URL: %+v", main.Env)
	}
	if *job.Spec.BackoffLimit != 0 || *job.Spec.ActiveDeadlineSeconds != 1800 || pod.ServiceAccountName != "borderline-collector" {
		t.Errorf("job settings: %+v", job.Spec)
	}
	for _, c := range slices.Concat(pod.InitContainers, pod.Containers) {
		s := c.SecurityContext
		if *s.AllowPrivilegeEscalation || !*s.ReadOnlyRootFilesystem || len(s.Capabilities.Add) != 0 || s.Capabilities.Drop[0] != "ALL" {
			t.Errorf("%s has too many privileges", c.Name)
		}
	}
	if !*pod.SecurityContext.RunAsNonRoot || pod.HostNetwork || pod.HostPID {
		t.Error("the pod has too many privileges")
	}

	rt = residencyTest("two")
	rt.Spec.Driver, rt.Spec.Duration = nil, &metav1.Duration{Duration: 10 * time.Minute}
	pod = config.job(rt).Spec.Template.Spec
	line = strings.Join(pod.Containers[0].Command, " ")
	if !strings.HasPrefix(line, "borderline run ") || !strings.HasSuffix(line, "--duration 10m0s") || strings.Contains(line, "--baseline") || len(pod.InitContainers) != 0 {
		t.Errorf("without a driver: %q", line)
	}
}

// This module keeps its own copy of these names.
func TestNamesMatchTheContract(t *testing.T) {
	contract, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "CONTRACT.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{testLabel + `: "true"`, `"schema": "` + summarySchema + `"`} {
		if !strings.Contains(string(contract), name) {
			t.Errorf("docs/CONTRACT.md does not mention %s", name)
		}
	}
}
