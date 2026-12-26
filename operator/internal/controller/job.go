package controller

import (
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/vtalla-hq/borderline/operator/api/v1alpha1"
)

const (
	// The chart's collector Service and NetworkPolicy select this label.
	componentLabel = "app.kubernetes.io/component"
	component      = "collector"
	containerName  = "borderline"
	installed      = "/opt/borderline/borderline"
	baselineDir    = "/etc/borderline/baseline"
	tlsDir         = "/etc/borderline/tls"
	workDir        = "/tmp"
	uid            = int64(65532)
)

// Config is the same for every test. The chart sets it.
type Config struct {
	Image          string // holds the borderline binary
	ServiceAccount string // may read the target namespace and nothing else
	DatabaseSecret string // key url
	TLSSecret      string // keys tls.crt, tls.key and ca.crt
}

func (c Config) job(t *v1alpha1.ResidencyTest) *batchv1.Job {
	no, yes := false, true
	user, noRetries, deadline := uid, int32(0), int64(t.Spec.TimeoutMinutes)*60
	hardened := &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes,
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
	labels := map[string]string{componentLabel: component, "app.kubernetes.io/name": "borderline"}

	args := []string{"run", "--namespace", t.Spec.TargetNamespace, "--people", fmt.Sprint(t.Spec.People), "--matcher", t.Spec.Matcher,
		"--listen", "0.0.0.0:7443", "--tls-cert", tlsDir + "/tls.crt", "--tls-key", tlsDir + "/tls.key", "--tls-client-ca", tlsDir + "/ca.crt",
		// The sensors have been waiting for this pod, and gRPC waits up to 2 minutes between attempts.
		"--sensor-timeout", "150s",
		// The pod's log is the one place the full report can be read from without the database.
		"--people-out", workDir + "/people.json", "--report-out", "/dev/stdout", "--summary-out", "/dev/termination-log", "--check"}

	volumes := []corev1.Volume{
		{Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: c.TLSSecret}}},
		{Name: "work", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
	}
	mounts := []corev1.VolumeMount{
		{Name: "tls", MountPath: tlsDir, ReadOnly: true},
		{Name: "work", MountPath: workDir},
	}
	if t.Spec.Baseline != nil {
		// Optional, so that a wrong name gives an error from borderline at once instead of a
		// pod that hangs until the deadline.
		volumes = append(volumes, corev1.Volume{Name: "baseline", VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: *t.Spec.Baseline, Optional: &yes}}})
		mounts = append(mounts, corev1.VolumeMount{Name: "baseline", MountPath: baselineDir, ReadOnly: true})
		args = append(args, "--baseline", baselineDir+"/baseline.json")
	}

	image, binary := c.Image, "borderline"
	var env []corev1.EnvVar
	var install []corev1.Container
	if d := t.Spec.Driver; d == nil {
		args = append(args, "--duration", t.Spec.Duration.Duration.String())
	} else {
		args = append(append(args, "--"), d.Command...)
		for _, e := range d.Env {
			env = append(env, corev1.EnvVar{Name: e.Name, Value: e.Value})
		}
		if d.Image != "" {
			// borderline runs the driver as its child, so both have to be in one container.
			image, binary = d.Image, installed
			opt := corev1.VolumeMount{Name: "bin", MountPath: "/opt/borderline"}
			volumes = append(volumes, corev1.Volume{Name: "bin", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
			install = []corev1.Container{{Name: "install", Image: c.Image, SecurityContext: hardened,
				Command:      []string{"cp", "/usr/local/bin/borderline", installed},
				VolumeMounts: []corev1.VolumeMount{opt}}}
			opt.ReadOnly = true
			mounts = append(mounts, opt)
		}
	}
	// Comes last so that a driver variable can't replace it.
	env = append(env, corev1.EnvVar{Name: "BORDERLINE_DATABASE_URL", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: c.DatabaseSecret}, Key: "url"}}})

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: t.Name, Namespace: t.Namespace, Labels: labels},
		Spec: batchv1.JobSpec{
			BackoffLimit: &noRetries, ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever, ServiceAccountName: c.ServiceAccount,
					// An interrupted run still has to save its report.
					TerminationGracePeriodSeconds: new(int64(60)),
					SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &yes, RunAsUser: &user, RunAsGroup: &user, FSGroup: &user,
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
					InitContainers: install, Volumes: volumes,
					Containers: []corev1.Container{{
						Name: containerName, Image: image, Command: append([]string{binary}, args...), Env: env, WorkingDir: workDir,
						Ports:           []corev1.ContainerPort{{Name: "grpc", ContainerPort: 7443}},
						SecurityContext: hardened, VolumeMounts: mounts,
						// If borderline fails before writing a summary, its last log lines say why.
						TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
					}},
				},
			},
		},
	}
}
