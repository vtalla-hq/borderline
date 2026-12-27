// Package ebpf records the outbound TCP connections and UDP traffic of the guarded
// namespace's pods, also when they skip the egress proxy. It sees addresses, never contents.
//
// What it can't see:
//   - Connections opened before the sensor started. Restart the app once it runs.
//   - What DNS queries ask for. A pod asks the cluster's DNS server, so the query counts
//     as cluster traffic, even if that server passes the name on to the outside.
//   - Anything sent on behalf of a pod by something else, such as another service in the
//     cluster, the kubelet, or a process on the node outside the pod's cgroup.
//   - Raw sockets, ICMP and SCTP. Only TCP and UDP are recorded.
//   - Host names. A direct connection is reported by address only.
//
// It records attempts: a TCP connection that was refused or blocked is reported too. Pods
// on the host network are recorded, with the node's address as their source.
package ebpf

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
)

// Config is what New needs.
type Config struct {
	Link *sensor.Link
	Pods *sensor.Pods
	Kube kubernetes.Interface
	// Node limits the sensor to pods of this node. Empty means all pods.
	Node string
	// CgroupRoot is where the node's cgroup v2 tree is mounted.
	CgroupRoot string
	// ProxyService is the egress proxy's Service in the test namespace. Connections to it
	// are the good ones, and its own pods are not watched.
	ProxyService string
	// ClusterCIDRs adds ranges that count as inside the cluster, for networks where the
	// nodes don't list their pod ranges.
	ClusterCIDRs []netip.Prefix
	// ExternalNamespaces hold fake vendors: services that stand for something outside.
	ExternalNamespaces []string

	ringBytes uint32 // tests make it small to lose events on purpose
}

func (c Config) check(pass guard.Pass) error {
	if !pass.Valid() {
		return fmt.Errorf("%w: the eBPF sensor needs a valid pass", guard.ErrRefused)
	}
	if slices.Contains(c.ExternalNamespaces, pass.Namespace()) {
		return fmt.Errorf("the test namespace %q can't be external too", pass.Namespace())
	}
	return nil
}

// routes tells where an address is. Names are filled in for services.
type routes struct {
	cluster  []netip.Prefix
	proxy    map[netip.Addr]bool
	internal map[netip.Addr]string
	external map[netip.Addr]string
}

func (r routes) find(ip netip.Addr) (pb.Route, string) {
	if r.proxy[ip] {
		return pb.Route_ROUTE_PROXY, ""
	}
	if name, ok := r.external[ip]; ok {
		return pb.Route_ROUTE_DIRECT, name
	}
	if name, ok := r.internal[ip]; ok {
		return pb.Route_ROUTE_CLUSTER, name
	}
	for _, p := range r.cluster {
		if p.Contains(ip) {
			return pb.Route_ROUTE_CLUSTER, ""
		}
	}
	return pb.Route_ROUTE_DIRECT, ""
}

// clusterRoutes reads the parts that need cluster-wide permissions: list on nodes and
// servicecidrs, and on pods and services in the external namespaces.
func (c Config) clusterRoutes(ctx context.Context) (routes, error) {
	r := routes{cluster: slices.Clone(c.ClusterCIDRs), external: map[netip.Addr]string{}}
	nodes, err := c.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return r, fmt.Errorf("cannot list nodes: %w", err)
	}
	for _, n := range nodes.Items {
		for _, cidr := range n.Spec.PodCIDRs {
			if p, err := netip.ParsePrefix(cidr); err == nil {
				r.cluster = append(r.cluster, p.Masked())
			}
		}
		for _, a := range n.Status.Addresses {
			if ip, err := netip.ParseAddr(a.Address); err == nil {
				r.cluster = append(r.cluster, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
			}
		}
	}
	ranges, err := c.Kube.NetworkingV1().ServiceCIDRs().List(ctx, metav1.ListOptions{})
	if err != nil && len(c.ClusterCIDRs) == 0 {
		return r, fmt.Errorf("cannot list service ranges, so give them with --cluster-cidrs: %w", err)
	}
	if err == nil {
		for _, s := range ranges.Items {
			for _, cidr := range s.Spec.CIDRs {
				if p, err := netip.ParsePrefix(cidr); err == nil {
					r.cluster = append(r.cluster, p.Masked())
				}
			}
		}
	}
	for _, ns := range c.ExternalNamespaces {
		pods, err := c.Kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return r, fmt.Errorf("cannot list pods in %s: %w", ns, err)
		}
		for i := range pods.Items {
			if !pods.Items[i].Spec.HostNetwork {
				addPod(r.external, &pods.Items[i])
			}
		}
		services, err := c.Kube.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return r, fmt.Errorf("cannot list services in %s: %w", ns, err)
		}
		for i := range services.Items {
			addService(r.external, &services.Items[i])
		}
	}
	return r, nil
}

// withNamespace adds the test namespace's own pods and services, and the proxy.
func (r routes) withNamespace(pods []*corev1.Pod, services []*corev1.Service, proxy *corev1.Service, proxyPods []*corev1.Pod) routes {
	r.internal, r.proxy = map[netip.Addr]string{}, map[netip.Addr]bool{}
	for _, p := range pods {
		addPod(r.internal, p)
	}
	for _, s := range services {
		addService(r.internal, s)
	}
	addresses := map[netip.Addr]string{}
	if proxy != nil {
		addService(addresses, proxy)
	}
	for _, p := range proxyPods {
		if !p.Spec.HostNetwork {
			addPod(addresses, p)
		}
	}
	for ip := range addresses {
		r.proxy[ip] = true
	}
	return r
}

func addPod(to map[netip.Addr]string, p *corev1.Pod) {
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return // its address may belong to another pod by now
	}
	for _, a := range p.Status.PodIPs {
		if ip, err := netip.ParseAddr(a.IP); err == nil {
			to[ip.Unmap()] = ""
		}
	}
}

func addService(to map[netip.Addr]string, s *corev1.Service) {
	for _, a := range s.Spec.ClusterIPs {
		if ip, err := netip.ParseAddr(a); err == nil { // "None" for headless services
			to[ip.Unmap()] = s.Name + "." + s.Namespace + ".svc.cluster.local"
		}
	}
}

// containerName finds the container whose ID is part of a cgroup path.
func containerName(pod *corev1.Pod, path string) string {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses} {
		for _, st := range list {
			// containerd://<id>
			if _, id, ok := strings.Cut(st.ContainerID, "://"); ok && id != "" && strings.Contains(path, id) {
				return st.Name
			}
		}
	}
	return ""
}
