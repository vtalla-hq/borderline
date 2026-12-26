// Package guard stops Borderline from reading traffic anywhere except a Kubernetes
// namespace that someone has explicitly labelled as a test.
package guard

import (
	"context"
	"errors"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// The label a person must put on the namespace.
const (
	Label = "borderline.vtalla-hq.github.io/test-namespace"
	Value = "true"
)

// ErrRefused wraps every refusal.
var ErrRefused = errors.New("refused by the safety guard")

// NamespaceReader returns a namespace's labels.
type NamespaceReader interface {
	Labels(ctx context.Context, namespace string) (map[string]string, error)
}

// Pass proves the check succeeded. Code that reads traffic takes one as a parameter;
// the zero value is not valid, and only Check returns a valid one.
type Pass struct{ namespace string }

// Valid reports whether the pass came from a successful Check.
func (p Pass) Valid() bool { return p.namespace != "" }

// Namespace is the namespace that was checked.
func (p Pass) Namespace() string { return p.namespace }

// Allows reports whether traffic from the namespace may be read.
func (p Pass) Allows(namespace string) bool { return p.Valid() && p.namespace == namespace }

// Check returns a Pass only if the namespace carries the test label. Any doubt is a refusal.
func Check(ctx context.Context, r NamespaceReader, namespace string) (Pass, error) {
	if namespace == "" {
		return Pass{}, fmt.Errorf("%w: no namespace given", ErrRefused)
	}
	labels, err := r.Labels(ctx, namespace)
	if err != nil {
		return Pass{}, fmt.Errorf("%w: cannot read namespace %q: %w", ErrRefused, namespace, err)
	}
	if got, ok := labels[Label]; !ok || got != Value {
		return Pass{}, fmt.Errorf("%w: namespace %q is not labelled %s=%s. Borderline reads decrypted traffic. "+
			"Add the label only to a test system you control", ErrRefused, namespace, Label, Value)
	}
	return Pass{namespace}, nil
}

// Watch repeats the check until ctx ends (nil) or the check fails (error). A removed label
// fails at once. API errors get three tries, so one network blip doesn't end a run.
func Watch(ctx context.Context, r NamespaceReader, p Pass, every time.Duration) error {
	if !p.Valid() {
		return fmt.Errorf("%w: no valid pass", ErrRefused)
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for failures := 0; ; {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		labels, err := r.Labels(ctx, p.namespace)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			if failures++; failures >= 3 {
				return fmt.Errorf("%w: cannot recheck namespace %q: %w", ErrRefused, p.namespace, err)
			}
		case labels[Label] != Value:
			return fmt.Errorf("%w: the test label was removed from namespace %q", ErrRefused, p.namespace)
		default:
			failures = 0
		}
	}
}

type kubeReader struct{ client kubernetes.Interface }

func (k kubeReader) Labels(ctx context.Context, namespace string) (map[string]string, error) {
	ns, err := k.client.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return ns.Labels, nil
}

// FromKubeconfig reads namespaces through the Kubernetes API. An empty path means the
// in-cluster config, then $KUBECONFIG, then ~/.kube/config.
func FromKubeconfig(path string) (NamespaceReader, error) {
	cfg, err := loadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("%w: no usable Kubernetes config: %w", ErrRefused, err)
	}
	cfg.Timeout = 10 * time.Second
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return kubeReader{client}, nil
}

func loadConfig(path string) (*rest.Config, error) {
	if path == "" {
		cfg, err := rest.InClusterConfig()
		if err == nil {
			return cfg, nil
		}
		if !errors.Is(err, rest.ErrNotInCluster) {
			return nil, err
		}
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = path
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, nil).ClientConfig()
}
