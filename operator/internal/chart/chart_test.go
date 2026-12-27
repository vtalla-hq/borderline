// Package chart checks what the Helm chart grants. It lives in this module because the
// Kubernetes types are already here.
// Run it with -count=1: Go caches passes and does not notice changes to the chart.
package chart

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const chart = "../../../deploy/helm/borderline"

func helm(t *testing.T, values ...string) ([]byte, error) {
	t.Helper()
	if _, err := exec.LookPath("helm"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("helm is not installed")
		}
		t.Skip("helm is not installed")
	}
	args := []string{"template", "borderline", chart, "--namespace", "borderline-system"}
	for _, v := range values {
		args = append(args, "--set", v)
	}
	var errs bytes.Buffer
	cmd := exec.CommandContext(t.Context(), "helm", args...)
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(errs.String())
	}
	return out, nil
}

// render decodes strictly, so a misspelt or misplaced field fails the test.
func render(t *testing.T, values ...string) []client.Object {
	t.Helper()
	out, err := helm(t, append([]string{"testNamespace=bank-test"}, values...)...)
	if err != nil {
		t.Fatal(err)
	}
	decoder := serializer.NewCodecFactory(scheme.Scheme, serializer.EnableStrict).UniversalDeserializer()
	reader := yaml.NewDocumentDecoder(io.NopCloser(bytes.NewReader(out)))
	defer func() { _ = reader.Close() }()
	var objects []client.Object
	buf := make([]byte, 1<<20)
	for {
		n, err := reader.Read(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if len(bytes.TrimSpace(buf[:n])) == 0 {
			continue
		}
		o, _, err := decoder.Decode(buf[:n], nil, nil)
		if runtime.IsMissingKind(err) {
			continue // only comments
		}
		if err != nil {
			t.Fatalf("%v in:\n%s", err, buf[:n])
		}
		objects = append(objects, o.(client.Object))
	}
	if len(objects) < 15 {
		t.Fatalf("only %d objects", len(objects))
	}
	return objects
}

func every(t *testing.T) []client.Object {
	return render(t, "proxy.upstreamCAConfigMap=vendor-ca", "ebpf.externalNamespaces={vendors}", "ebpf.clusterCIDRs={10.0.0.0/8}")
}

func template(o client.Object) *corev1.PodTemplateSpec {
	switch w := o.(type) {
	case *appsv1.Deployment:
		return &w.Spec.Template
	case *appsv1.DaemonSet:
		return &w.Spec.Template
	}
	return nil
}

func TestOnlyTheEBPFSensorHasPrivileges(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range every(t) {
		pod := template(o)
		if pod == nil {
			continue
		}
		name, spec := o.GetName(), pod.Spec
		seen[name] = true
		sensor := name == "borderline-ebpf"
		if spec.HostNetwork || spec.HostPID || spec.HostIPC {
			t.Errorf("%s uses a host namespace", name)
		}
		if p := spec.SecurityContext; p.SeccompProfile == nil || p.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Errorf("%s has no seccomp profile", name)
		} else if nonRoot := p.RunAsNonRoot != nil && *p.RunAsNonRoot; nonRoot == sensor {
			t.Errorf("%s: runAsNonRoot is %v", name, nonRoot)
		}
		for _, v := range spec.Volumes {
			if v.HostPath != nil && (!sensor || v.HostPath.Path != "/sys/fs/cgroup") {
				t.Errorf("%s mounts %s from the host", name, v.HostPath.Path)
			}
		}
		for _, c := range spec.Containers {
			s := c.SecurityContext
			if s.Privileged != nil && *s.Privileged || s.AllowPrivilegeEscalation == nil || *s.AllowPrivilegeEscalation ||
				s.ReadOnlyRootFilesystem == nil || !*s.ReadOnlyRootFilesystem || !slices.Equal(s.Capabilities.Drop, []corev1.Capability{"ALL"}) {
				t.Errorf("%s is not hardened: %+v", name, s)
			}
			var want []corev1.Capability
			if sensor {
				want = []corev1.Capability{"BPF", "PERFMON", "NET_ADMIN"}
			}
			if !slices.Equal(s.Capabilities.Add, want) {
				t.Errorf("%s adds %v, want %v", name, s.Capabilities.Add, want)
			}
			for _, m := range c.VolumeMounts {
				if !m.ReadOnly {
					t.Errorf("%s can write to %s", name, m.MountPath)
				}
			}
			for _, p := range c.Ports {
				if p.HostPort != 0 {
					t.Errorf("%s opens port %d on the node", name, p.HostPort)
				}
			}
			if c.Resources.Limits.Memory().IsZero() {
				t.Errorf("%s has no memory limit", name)
			}
		}
	}
	for _, name := range []string{"borderline-operator", "borderline-proxy", "borderline-ebpf"} {
		if !seen[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

// The full list of permissions. Anything new has to be added here on purpose.
func TestPermissions(t *testing.T) {
	const group = "borderline.vtalla-hq.github.io"
	want := map[string][]string{
		"/borderline-guard": {"/namespaces[bank-test] get"},
		"/borderline-ebpf":  {"/nodes list", "networking.k8s.io/servicecidrs list"},
		"borderline-system/borderline-operator": {group + "/residencytests get,list,watch", group + "/residencytests/status update",
			group + "/residencytests/finalizers update", "batch/jobs get,list,watch,create", "/pods list"},
		"bank-test/borderline-sensors":     {"/pods list,watch", "/services list,watch", "batch/jobs get"},
		"vendors/borderline-ebpf-external": {"/pods list", "/services list"},
	}
	for _, o := range every(t) {
		var rules []rbacv1.PolicyRule
		key := o.GetName()
		switch r := o.(type) {
		case *rbacv1.ClusterRole:
			rules, key = r.Rules, "/"+key
		case *rbacv1.Role:
			ns := r.Namespace
			if ns == "" {
				ns = "borderline-system"
			}
			rules, key = r.Rules, ns+"/"+key
		default:
			continue
		}
		var got []string
		for _, r := range rules {
			for _, g := range r.APIGroups {
				for _, res := range r.Resources {
					if len(r.ResourceNames) > 0 {
						res += "[" + strings.Join(r.ResourceNames, ",") + "]"
					}
					got = append(got, g+"/"+res+" "+strings.Join(r.Verbs, ","))
				}
			}
		}
		if !slices.Equal(got, want[key]) {
			t.Errorf("%s grants\n%q, want\n%q", key, got, want[key])
		}
		delete(want, key)
	}
	if len(want) > 0 {
		t.Errorf("missing roles: %v", want)
	}
}

// Labels, names and ports are repeated in several files.
func TestPartsFitTogether(t *testing.T) {
	objects := every(t)
	accounts := map[string]bool{}
	var pods []*corev1.PodTemplateSpec
	for _, o := range objects {
		if _, ok := o.(*corev1.ServiceAccount); ok {
			accounts[o.GetName()] = true
		}
		if p := template(o); p != nil {
			pods = append(pods, p)
		}
		// The operator's tests check that Jobs carry these labels.
		if s, ok := o.(*corev1.Service); ok && s.Name == "borderline-collector" {
			if !labels.SelectorFromSet(s.Spec.Selector).Matches(labels.Set{"app.kubernetes.io/name": "borderline", "app.kubernetes.io/component": "collector"}) {
				t.Errorf("the collector Service does not select the Job: %v", s.Spec.Selector)
			}
		}
	}
	if !accounts["borderline-collector"] {
		t.Error("the Jobs' service account is missing")
	}
	for _, p := range pods {
		if !accounts[p.Spec.ServiceAccountName] {
			t.Errorf("no service account %q", p.Spec.ServiceAccountName)
		}
	}
	policies := 0
	for _, o := range objects {
		switch o := o.(type) {
		case *corev1.Service:
			if o.Name == "borderline-collector" {
				continue
			}
			if !slices.ContainsFunc(pods, func(p *corev1.PodTemplateSpec) bool {
				return labels.SelectorFromSet(o.Spec.Selector).Matches(labels.Set(p.Labels))
			}) {
				t.Errorf("Service %s selects no pod", o.Name)
			}
		case *networkingv1.NetworkPolicy:
			policies++
			for _, r := range o.Spec.Ingress {
				if len(r.From) == 0 {
					t.Errorf("NetworkPolicy %s lets everyone in", o.Name)
				}
			}
		case *corev1.Namespace, *corev1.Secret:
			t.Errorf("the chart must not create %T %s", o, o.GetName())
		}
	}
	if policies != 3 {
		t.Errorf("%d network policies, want 3", policies)
	}
}

func TestRefusesBadNamespaces(t *testing.T) {
	for value, want := range map[string]string{"testNamespace=": "testNamespace is required", "testNamespace=borderline-system": "must not be the release namespace"} {
		if _, err := helm(t, value); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", value, err)
		}
	}
}
