package sensor

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
)

const byIP = "ip"

// Pods watches the pods and services of the guarded namespace, and no other.
type Pods struct {
	client    kubernetes.Interface
	namespace string
	pods      cache.SharedIndexInformer
	services  cache.SharedIndexInformer
	cronJobs  sync.Map // job name to CronJob name
}

// Client connects to the same cluster as guard.FromKubeconfig with the same path.
func Client(path string) (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if path != "" || errors.Is(err, rest.ErrNotInCluster) {
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		rules.ExplicitPath = path
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, nil).ClientConfig()
	}
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

// NewPods starts watching and waits for the lists. It needs list and watch on pods and
// services in the namespace, and works better with get on jobs.
func NewPods(ctx context.Context, pass guard.Pass, client kubernetes.Interface) (*Pods, error) {
	if !pass.Valid() {
		return nil, fmt.Errorf("%w: watching pods needs a valid pass", guard.ErrRefused)
	}
	f := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithNamespace(pass.Namespace()))
	p := &Pods{client: client, namespace: pass.Namespace(),
		pods: f.Core().V1().Pods().Informer(), services: f.Core().V1().Services().Informer()}
	if err := p.pods.AddIndexers(cache.Indexers{byIP: podIPs}); err != nil {
		return nil, err
	}
	f.Start(ctx.Done())
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if !cache.WaitForCacheSync(wait.Done(), p.pods.HasSynced, p.services.HasSynced) {
		return nil, fmt.Errorf("cannot list pods and services in %s; check the service account's permissions", p.namespace)
	}
	return p, nil
}

func podIPs(obj any) ([]string, error) {
	pod, ok := obj.(*corev1.Pod)
	// Finished pods keep their address in the API after another pod got it, and pods on
	// the host network share the node's.
	if !ok || pod.Spec.HostNetwork || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		return nil, nil
	}
	var out []string
	for _, ip := range pod.Status.PodIPs {
		if a, err := netip.ParseAddr(ip.IP); err == nil {
			out = append(out, a.String())
		}
	}
	return out, nil
}

// ByIP finds the pod with an address. A pod can send before its address has reached the
// API, so an unknown one is asked for again during a second.
func (p *Pods) ByIP(ctx context.Context, ip netip.Addr) (*corev1.Pod, bool) {
	for range 10 {
		if pod, ok := p.byIP(ip); ok {
			return pod, true
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return p.byIP(ip)
}

func (p *Pods) byIP(ip netip.Addr) (*corev1.Pod, bool) {
	found, err := p.pods.GetIndexer().ByIndex(byIP, ip.Unmap().WithZone("").String())
	if err != nil || len(found) == 0 {
		return nil, false
	}
	return found[0].(*corev1.Pod), true
}

// All lists the namespace's pods.
func (p *Pods) All() []*corev1.Pod { return all[corev1.Pod](p.pods) }

// Services lists the namespace's services.
func (p *Pods) Services() []*corev1.Service { return all[corev1.Service](p.services) }

func all[T any](i cache.SharedIndexInformer) []*T {
	var out []*T
	for _, o := range i.GetStore().List() {
		out = append(out, o.(*T))
	}
	return out
}

// Selected lists the pods behind a service.
func (p *Pods) Selected(s *corev1.Service) []*corev1.Pod {
	if len(s.Spec.Selector) == 0 {
		return nil
	}
	var out []*corev1.Pod
	for _, pod := range p.All() {
		if labels.SelectorFromSet(s.Spec.Selector).Matches(labels.Set(pod.Labels)) {
			out = append(out, pod)
		}
	}
	return out
}

// Source describes a pod for the collector.
func (p *Pods) Source(ctx context.Context, pod *corev1.Pod) *pb.Source {
	return &pb.Source{Namespace: pod.Namespace, Workload: p.workload(ctx, pod), Pod: pod.Name, Ip: pod.Status.PodIP}
}

func (p *Pods) workload(ctx context.Context, pod *corev1.Pod) string {
	owner := metav1.GetControllerOf(pod)
	if owner == nil {
		return ""
	}
	switch owner.Kind {
	case "ReplicaSet":
		// A Deployment names its ReplicaSets after itself plus this label's value.
		if hash := pod.Labels["pod-template-hash"]; hash != "" {
			return strings.TrimSuffix(owner.Name, "-"+hash)
		}
	case "Job":
		return p.cronJob(ctx, owner.Name)
	}
	return owner.Name
}

func (p *Pods) cronJob(ctx context.Context, job string) string {
	if name, ok := p.cronJobs.Load(job); ok {
		return name.(string)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	j, err := p.client.BatchV1().Jobs(p.namespace).Get(ctx, job, metav1.GetOptions{})
	if err != nil {
		return job // no permission, or the job is gone: its own name is still useful
	}
	name := job
	if owner := metav1.GetControllerOf(j); owner != nil {
		name = owner.Name
	}
	p.cronJobs.Store(job, name)
	return name
}

// SourceByIP describes the pod with an address, if it is in the guarded namespace.
func (p *Pods) SourceByIP(ctx context.Context, ip netip.Addr) (*pb.Source, bool) {
	pod, ok := p.ByIP(ctx, ip)
	if !ok {
		return nil, false
	}
	return p.Source(ctx, pod), true
}
