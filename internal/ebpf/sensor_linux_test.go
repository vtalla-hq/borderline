package ebpf

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

const (
	appEnv       = "BORDERLINE_TEST_APP" // set in the child processes that play the app
	privilegeEnv = "BORDERLINE_EBPF_TEST"
)

func TestMain(m *testing.M) {
	if os.Getenv(appEnv) != "" {
		for _, a := range os.Args[1:] {
			act(a)
		}
		return
	}
	os.Exit(m.Run())
}

// act does one thing an app may do: "tcp ADDR", "udp ADDR" (connected socket), "udpto
// ADDR" (unconnected), "udpconnect ADDR" (connects, sends nothing). Whether anybody
// answers doesn't matter.
func act(what string) {
	how, addr, _ := strings.Cut(what, " ")
	switch how {
	case "bench": // ADDR is a count; prints the nanoseconds each connect took
		n, _ := strconv.Atoi(addr)
		to := &syscall.SockaddrInet4{Port: 1, Addr: [4]byte{10, 96, 0, 10}}
		var spent time.Duration
		for range n {
			fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			begun := time.Now()
			_ = syscall.Connect(fd, to)
			spent += time.Since(begun)
			_ = syscall.Close(fd)
		}
		fmt.Print(float64(spent.Nanoseconds()) / float64(n))
	case "tcp":
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			_ = c.Close()
		}
	case "udp", "udpconnect":
		c, err := net.Dial("udp", addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		for range 5 {
			if how == "udp" {
				_, _ = c.Write([]byte("k1A"))
			}
		}
	case "udpto", "udpto6":
		network := "udp4"
		if how == "udpto6" {
			network = "udp6"
		}
		c, err := net.ListenPacket(network, ":0")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		to := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(addr))
		for range 5 {
			_, _ = c.WriteTo([]byte("k1A"), to)
		}
	case "mapped": // an IPv6 socket talking to an IPv4 address
		ap := netip.MustParseAddrPort(addr)
		fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_STREAM, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_ = syscall.Connect(fd, &syscall.SockaddrInet6{Port: int(ap.Port()), Addr: ap.Addr().As16()})
	}
}

// node is a fake Kubernetes node: a real cgroup tree and a pretend API.
type node struct {
	t    testing.TB
	root string
	kube *fake.Clientset
}

func newNode(t testing.TB) *node {
	t.Helper()
	if os.Getenv(privilegeEnv) == "" {
		t.Skip("needs root and a cgroup v2 tree; run internal/ebpf/test-privileged.sh")
	}
	n := &node{t: t, root: "/sys/fs/cgroup", kube: fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Spec: corev1.NodeSpec{PodCIDRs: []string{"10.244.0.0/16"}}},
		&networkingv1.ServiceCIDR{ObjectMeta: metav1.ObjectMeta{Name: "kubernetes"}, Spec: networkingv1.ServiceCIDRSpec{CIDRs: []string{"10.96.0.0/16"}}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "borderline-proxy", Namespace: "bank"},
			Spec: corev1.ServiceSpec{ClusterIPs: []string{"10.96.0.7"}, Selector: map[string]string{"app": "proxy"}}},
	)}
	n.mkdir("kubepods.slice/kubepods-besteffort.slice")
	return n
}

func (n *node) mkdir(path string) string {
	n.t.Helper()
	dir := filepath.Join(n.root, path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		n.t.Fatal(err)
	}
	return dir
}

// cgroup makes a pod's cgroups the way containerd does and returns the container's.
func (n *node) cgroup(number int) string {
	uid := strings.ReplaceAll(uid(number), "-", "_")
	return n.mkdir(fmt.Sprintf("kubepods.slice/kubepods-besteffort.slice/kubepods-besteffort-pod%s.slice/cri-containerd-c%d.scope", uid, number))
}

func uid(number int) string { return fmt.Sprintf("11111111-2222-3333-4444-%012d", number) }

// pod tells the API about a pod.
func (n *node) pod(number int, namespace, app string) {
	n.t.Helper()
	yes := true
	_, err := n.kube.CoreV1().Pods(namespace).Create(n.t.Context(), &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: app + "-0", Namespace: namespace, UID: types.UID(uid(number)), Labels: map[string]string{"app": app},
			OwnerReferences: []metav1.OwnerReference{{Kind: "StatefulSet", Name: app, Controller: &yes}}},
		Spec: corev1.PodSpec{NodeName: "n1"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: fmt.Sprintf("10.244.0.%d", number),
			ContainerStatuses: []corev1.ContainerStatus{{Name: "main", ContainerID: fmt.Sprintf("containerd://c%d", number)}}},
	}, metav1.CreateOptions{})
	if err != nil {
		n.t.Fatal(err)
	}
}

// app runs actions in a child process inside a cgroup and returns what it printed.
func (n *node) app(cgroup string, actions ...string) string {
	n.t.Helper()
	dir, err := os.Open(cgroup)
	if err != nil {
		n.t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	cmd := exec.Command(os.Args[0], actions...)
	cmd.Env = append(os.Environ(), appEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(dir.Fd())}
	out, err := cmd.CombinedOutput()
	if err != nil {
		n.t.Fatalf("%v: %v\n%s", actions, err, out)
	}
	return string(out)
}

type running struct {
	*Sensor
	collector *sensortest.Collector
	stop      func()
}

func (n *node) sensor(ringBytes uint32) running {
	n.t.Helper()
	c := sensortest.Start(n.t)
	pass := sensortest.Pass(n.t, "bank")
	pods, err := sensor.NewPods(n.t.Context(), pass, n.kube)
	if err != nil {
		n.t.Fatal(err)
	}
	s, err := New(pass, Config{Link: c.Link(n.t, "bank", pb.SensorKind_SENSOR_KIND_EBPF), Pods: pods, Kube: n.kube, Node: "n1",
		CgroupRoot: n.root, ProxyService: "borderline-proxy", ringBytes: ringBytes})
	if err != nil {
		n.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = s.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	n.t.Cleanup(stop)
	for on := uint32(0); on == 0; time.Sleep(time.Millisecond) {
		if err := s.objs.Enabled.Get(&on); err != nil {
			n.t.Fatal(err)
		}
	}
	return running{s, c, stop}
}

func describe(c *pb.ReportConnectionRequest) string {
	d := c.GetDestination()
	return fmt.Sprintf("%s %s %s", c.GetProtocol(), netip.AddrPortFrom(netip.MustParseAddr(d.GetIp()), uint16(d.GetPort())), strings.TrimPrefix(c.GetRoute().String(), "ROUTE_"))
}

func TestConnectionsAreRecorded(t *testing.T) {
	n := newNode(t)
	app, other, proxy := n.cgroup(1), n.cgroup(2), n.cgroup(3)
	n.pod(1, "bank", "web")
	n.pod(2, "elsewhere", "secret")
	n.pod(3, "bank", "proxy")
	s := n.sensor(0)

	n.app(app,
		"tcp 203.0.113.9:443", "tcp [2001:db8::9]:443", "mapped 203.0.113.9:8443",
		"udp 203.0.113.9:8125", "udp [2001:db8::9]:8125", "udpto 203.0.113.9:514", "udpto6 [2001:db8::9]:514",
		"udpconnect 203.0.113.9:9", // sends nothing, so it isn't a connection
		"tcp 10.96.0.7:3128", "tcp 10.96.0.10:80", "udpto 10.96.0.10:53",
		"tcp 127.0.0.1:1", "udp 127.0.0.1:1", "tcp [::1]:1", // stay inside the pod
	)
	n.app(other, "tcp 203.0.113.66:443", "udp 203.0.113.66:53")
	n.app(proxy, "tcp 203.0.113.77:443")
	n.app(n.root, "tcp 203.0.113.88:443", "udp 203.0.113.88:53") // not in any pod

	want := []string{
		"tcp 203.0.113.9:443 DIRECT", "tcp [2001:db8::9]:443 DIRECT", "tcp 203.0.113.9:8443 DIRECT",
		"udp 203.0.113.9:8125 DIRECT", "udp [2001:db8::9]:8125 DIRECT", "udp 203.0.113.9:514 DIRECT", "udp [2001:db8::9]:514 DIRECT",
		"tcp 10.96.0.7:3128 PROXY", "tcp 10.96.0.10:80 CLUSTER", "udp 10.96.0.10:53 CLUSTER",
	}
	s.stop() // reads what is left in the buffer
	sensortest.Wait(t, s.collector.Connections, len(want))
	time.Sleep(200 * time.Millisecond) // anything extra would arrive now
	var got []string
	for _, c := range s.collector.Connections() {
		got = append(got, describe(c))
		if src := c.GetSource(); src.GetPod() != "web-0" || src.GetWorkload() != "web" || src.GetNamespace() != "bank" {
			t.Errorf("source %v", src)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if d := s.Link.Dropped(); d != 0 {
		t.Errorf("%d events lost", d)
	}
	id, err := cgroupID(app)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range s.byUID {
		if c.pod.Name == "web-0" && s.container(c, id) != "main" {
			t.Errorf("container %q, want main", s.container(c, id))
		}
	}
}

func TestPodsStartedLater(t *testing.T) {
	n := newNode(t)
	s := n.sensor(0)
	cgroup := n.cgroup(11)
	// The pod connects before the API has told the sensor about it.
	n.app(cgroup, "tcp 203.0.113.9:1", "tcp 203.0.113.9:2", "udpto 203.0.113.9:3")
	n.pod(11, "bank", "late")
	deadline := time.Now().Add(5 * time.Second)
	for s.Link.Dropped() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// Five datagrams were sent, and each is counted because nothing is remembered yet.
	if got := s.Link.Dropped(); got != 2+5 {
		t.Errorf("%d early events counted, want 7", got)
	}
	n.app(cgroup, "tcp 203.0.113.9:4")
	if got := describe(sensortest.Wait(t, s.collector.Connections, 1)[0]); got != "tcp 203.0.113.9:4 DIRECT" {
		t.Errorf("got %s", got)
	}
}

func TestLostEventsAreCounted(t *testing.T) {
	n := newNode(t)
	cgroup := n.cgroup(21)
	n.pod(21, "bank", "busy")
	s := n.sensor(4096) // room for about 60 events
	var actions []string
	const total = 3000
	for i := range total {
		actions = append(actions, fmt.Sprintf("tcp 203.0.113.9:%d", i+1))
	}
	s.mu.Lock() // the reader gets stuck, so the buffer fills
	n.app(cgroup, actions...)
	s.mu.Unlock()
	s.stop()
	if err := s.Link.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	dropped, got := int(s.Link.Dropped()), len(s.collector.Connections())
	if dropped == 0 || dropped+got != total {
		t.Errorf("%d recorded + %d lost, want %d in all and some lost", got, dropped, total)
	}
}

// BenchmarkConnect measures a refused TCP connection to a local address, which is nearly
// all connect() cost. The app is a process of its own, as in a cluster.
func BenchmarkConnect(b *testing.B) {
	for _, on := range []bool{false, true} {
		b.Run(fmt.Sprintf("sensor=%v", on), func(b *testing.B) {
			n := newNode(b)
			cgroup := n.cgroup(31)
			if on {
				n.pod(31, "bank", "bench")
				n.sensor(0)
			}
			took, err := strconv.ParseFloat(n.app(cgroup, fmt.Sprintf("bench %d", b.N)), 64)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(took, "ns/connect")
			b.ReportMetric(0, "ns/op") // would include starting the process
		})
	}
}
