package ebpf

import (
	"net/netip"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

func pod(namespace, name, ip string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIPs: []corev1.PodIP{{IP: ip}}}}
}

func service(namespace, name string, ips ...string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}, Spec: corev1.ServiceSpec{ClusterIPs: ips}}
}

func TestRoutes(t *testing.T) {
	c := Config{ExternalNamespaces: []string{"vendors"}, Kube: fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n"}, Spec: corev1.NodeSpec{PodCIDRs: []string{"10.244.0.0/24", "fd00:244::/64"}},
			Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Address: "172.18.0.2"}, {Address: "n"}}}},
		&networkingv1.ServiceCIDR{ObjectMeta: metav1.ObjectMeta{Name: "kubernetes"}, Spec: networkingv1.ServiceCIDRSpec{CIDRs: []string{"10.96.0.0/16"}}},
		pod("vendors", "logs-0", "10.244.0.50"), service("vendors", "logs", "10.96.0.50"),
	)}
	base, err := c.clusterRoutes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	proxy, web := service("bank", "borderline-proxy", "10.96.0.7"), service("bank", "web", "10.96.0.8")
	proxyPod := pod("bank", "proxy-0", "10.244.0.7")
	r := base.withNamespace([]*corev1.Pod{proxyPod, pod("bank", "web-0", "10.99.0.8")},
		[]*corev1.Service{proxy, web, service("bank", "headless", "None")}, proxy, []*corev1.Pod{proxyPod})

	for ip, want := range map[string]struct {
		route pb.Route
		host  string
	}{
		"10.96.0.7":     {pb.Route_ROUTE_PROXY, ""},
		"10.244.0.7":    {pb.Route_ROUTE_PROXY, ""},
		"10.96.0.8":     {pb.Route_ROUTE_CLUSTER, "web.bank.svc.cluster.local"},
		"10.99.0.8":     {pb.Route_ROUTE_CLUSTER, ""}, // a pod outside the listed ranges
		"10.96.0.10":    {pb.Route_ROUTE_CLUSTER, ""},
		"10.244.0.9":    {pb.Route_ROUTE_CLUSTER, ""},
		"fd00:244::9":   {pb.Route_ROUTE_CLUSTER, ""},
		"172.18.0.2":    {pb.Route_ROUTE_CLUSTER, ""},
		"10.96.0.50":    {pb.Route_ROUTE_DIRECT, "logs.vendors.svc.cluster.local"}, // a fake vendor
		"10.244.0.50":   {pb.Route_ROUTE_DIRECT, ""},
		"203.0.113.9":   {pb.Route_ROUTE_DIRECT, ""},
		"172.18.0.3":    {pb.Route_ROUTE_DIRECT, ""},
		"2001:db8::1":   {pb.Route_ROUTE_DIRECT, ""},
		"169.254.1.169": {pb.Route_ROUTE_DIRECT, ""},
	} {
		if route, host := r.find(netip.MustParseAddr(ip)); route != want.route || host != want.host {
			t.Errorf("%s: got %v %q, want %v %q", ip, route, host, want.route, want.host)
		}
	}
}

func TestNewRefuses(t *testing.T) {
	if _, err := New(guard.Pass{}, Config{}); err == nil {
		t.Error("accepted an empty pass")
	}
	// Treating the test namespace as external would report its internal traffic as leaving.
	if _, err := New(sensortest.Pass(t, "bank"), Config{ExternalNamespaces: []string{"bank"}}); err == nil {
		t.Error("accepted the test namespace as external")
	}
}

func TestContainerName(t *testing.T) {
	p := &corev1.Pod{Status: corev1.PodStatus{
		ContainerStatuses:     []corev1.ContainerStatus{{Name: "app", ContainerID: "containerd://aaa111"}, {Name: "starting"}},
		InitContainerStatuses: []corev1.ContainerStatus{{Name: "init", ContainerID: "containerd://bbb222"}},
	}}
	for path, want := range map[string]string{
		"/cri-containerd-aaa111.scope": "app", "/cri-containerd-bbb222.scope/child": "init", "/cri-containerd-ccc.scope": "", "": "",
	} {
		if got := containerName(p, path); got != want {
			t.Errorf("%q: got %q, want %q", path, got, want)
		}
	}
}
