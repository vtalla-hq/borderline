// Package controller runs ResidencyTests as Jobs and copies their results into the status.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/vtalla-hq/borderline/operator/api/v1alpha1"
)

// These repeat docs/CONTRACT.md, because this module does not import the main one: every
// dependency update there would otherwise break the build here.
const (
	testLabel     = "borderline.vtalla-hq.github.io/test-namespace"
	summarySchema = "borderline.summary/v1"
)

type summary struct {
	Schema     string `json:"schema"`
	RunID      string `json:"run_id"`
	Verdict    string `json:"verdict"`
	Leaks      int32  `json:"leaks"`
	NewLeaks   int32  `json:"new_leaks"`
	Unreadable int32  `json:"unreadable"`
}

// How soon to look again while another test is running.
const waitForOther = 10 * time.Second

// Reconciler handles the ResidencyTests of one namespace. Its client must read Jobs, Pods
// and Namespaces straight from the API server: a stale copy could start two tests at once.
type Reconciler struct {
	client.Client
	Config Config
}

// SetupWithManager registers the controller. Reconciles run one at a time (the default),
// which the check for other running tests depends on.
func (r *Reconciler) SetupWithManager(m ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(m).For(&v1alpha1.ResidencyTest{}).Owns(&batchv1.Job{}).Complete(r)
}

// Reconcile moves one test forward.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var t v1alpha1.ResidencyTest
	if err := r.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !t.DeletionTimestamp.IsZero() || meta.IsStatusConditionTrue(t.Status.Conditions, v1alpha1.ConditionFinished) {
		return ctrl.Result{}, nil
	}
	if t.Status.JobName == "" {
		return r.start(ctx, &t)
	}
	return ctrl.Result{}, r.follow(ctx, &t)
}

func (r *Reconciler) start(ctx context.Context, t *v1alpha1.ResidencyTest) (ctrl.Result, error) {
	why, err := r.refusal(ctx, t.Spec.TargetNamespace)
	if err != nil {
		return ctrl.Result{}, err
	}
	if why != "" {
		return ctrl.Result{}, r.finish(ctx, t, v1alpha1.Refused, "Refused", why)
	}

	// All sensors talk to one collector address and a collector serves one run.
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(t.Namespace), client.MatchingLabels{componentLabel: component}); err != nil {
		return ctrl.Result{}, err
	}
	for _, j := range jobs.Items {
		if over, _ := jobOver(&j); !over && !metav1.IsControlledBy(&j, t) {
			return r.wait(ctx, t, "waiting for Job "+j.Name)
		}
	}

	job := r.Config.job(t)
	if err := controllerutil.SetControllerReference(t, job, r.Scheme()); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.Create(ctx, job); apierrors.IsAlreadyExists(err) {
		var old batchv1.Job
		if err := r.Get(ctx, client.ObjectKeyFromObject(job), &old); err != nil {
			return ctrl.Result{}, err
		}
		// Ours if the operator stopped between creating the Job and saving the status.
		if !metav1.IsControlledBy(&old, t) {
			return r.wait(ctx, t, "waiting for an older Job named "+old.Name+" to be deleted")
		}
	} else if err != nil {
		return ctrl.Result{}, err
	}
	now := metav1.Now()
	t.Status.Phase, t.Status.Message, t.Status.JobName, t.Status.StartedAt = v1alpha1.Running, "", job.Name, &now
	return ctrl.Result{}, r.Status().Update(ctx, t)
}

// refusal says why the namespace may not be tested, or "" if it may. `borderline run` makes
// the binding check inside the Job, and repeats it during the run; checking here as well
// means a refused namespace never gets as far as a pod. An API error other than "not found"
// or "forbidden" decides nothing, so the caller has to try again.
func (r *Reconciler) refusal(ctx context.Context, name string) (string, error) {
	var ns corev1.Namespace
	err := r.Get(ctx, client.ObjectKey{Name: name}, &ns)
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return "refused by the safety guard: " + err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	if ns.Labels[testLabel] != "true" {
		return fmt.Sprintf("refused by the safety guard: namespace %q is not labelled %s=true. "+
			"Add the label only to a test system you control, then create another ResidencyTest", name, testLabel), nil
	}
	return "", nil
}

func (r *Reconciler) wait(ctx context.Context, t *v1alpha1.ResidencyTest, why string) (ctrl.Result, error) {
	t.Status.Phase, t.Status.Message = v1alpha1.Pending, why
	return ctrl.Result{RequeueAfter: waitForOther}, r.Status().Update(ctx, t)
}

func (r *Reconciler) follow(ctx context.Context, t *v1alpha1.ResidencyTest) error {
	var job batchv1.Job
	err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Status.JobName}, &job)
	if apierrors.IsNotFound(err) {
		return r.finish(ctx, t, v1alpha1.Error, "Error", "the Job was deleted before it finished")
	}
	if err != nil {
		return err
	}
	over, why := jobOver(&job)
	if !over {
		return nil // the watch on Jobs brings us back
	}
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(t.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name}); err != nil {
		return err
	}
	for _, p := range pods.Items {
		for _, c := range p.Status.ContainerStatuses {
			if c.Name == containerName && c.State.Terminated != nil {
				return r.record(ctx, t, c.State.Terminated.ExitCode, c.State.Terminated.Message)
			}
		}
	}
	return r.finish(ctx, t, v1alpha1.Error, "Error", "the Job ended without a result: "+why)
}

// record turns the exit code and termination message into the final status. The exit codes
// are listed in docs/CONTRACT.md.
func (r *Reconciler) record(ctx context.Context, t *v1alpha1.ResidencyTest, code int32, message string) error {
	t.Status.ExitCode = &code
	s, err := parseSummary(message)
	if err == nil {
		t.Status.RunID, t.Status.Verdict = s.RunID, s.Verdict
		t.Status.Leaks, t.Status.NewLeaks, t.Status.Unreadable = &s.Leaks, &s.NewLeaks, &s.Unreadable
		message = fmt.Sprintf("borderline exited with code %d; its Job log has the details", code)
	}
	switch code {
	case 0, 4, 5:
		if err != nil {
			return r.finish(ctx, t, v1alpha1.Error, "Error", fmt.Sprintf("exit code %d, but %v", code, err))
		}
	case 3:
		return r.finish(ctx, t, v1alpha1.Refused, "Refused", message)
	default:
		return r.finish(ctx, t, v1alpha1.Error, "Error", message)
	}
	switch code {
	case 4:
		return r.finish(ctx, t, v1alpha1.Finished, "NewLeaks", "at least one leak is not in the baseline")
	case 5:
		return r.finish(ctx, t, v1alpha1.Finished, "Incomplete", "no new leak was seen, but some traffic was not checked")
	}
	return r.finish(ctx, t, v1alpha1.Finished, "NoNewLeaks", "no leak outside the baseline was seen; this is not proof of safety")
}

func (r *Reconciler) finish(ctx context.Context, t *v1alpha1.ResidencyTest, p v1alpha1.Phase, reason, message string) error {
	const limit = 1024
	message = strings.ToValidUTF8(strings.TrimSpace(message), "?")
	if len(message) > limit {
		// Errors are at the end of a log.
		message = strings.ToValidUTF8("..."+message[len(message)-limit:], "")
	}
	now := metav1.Now()
	t.Status.Phase, t.Status.Message, t.Status.FinishedAt = p, message, &now
	meta.SetStatusCondition(&t.Status.Conditions, metav1.Condition{Type: v1alpha1.ConditionFinished,
		Status: metav1.ConditionTrue, Reason: reason, Message: message, ObservedGeneration: t.Generation})
	return r.Status().Update(ctx, t)
}

func parseSummary(message string) (summary, error) {
	var s summary
	if err := json.Unmarshal([]byte(message), &s); err != nil {
		return s, fmt.Errorf("the summary is not readable: %w", err)
	}
	if s.Schema != summarySchema {
		return s, errors.New("the summary has an unknown schema")
	}
	return s, nil
}

func jobOver(j *batchv1.Job) (over bool, why string) {
	for _, c := range j.Status.Conditions {
		if (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue {
			return true, c.Reason + ": " + c.Message
		}
	}
	return false, ""
}
