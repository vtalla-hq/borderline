package ebpf

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/link"
	"github.com/cilium/ebpf/ringbuf"
	"github.com/cilium/ebpf/rlimit"
	"google.golang.org/protobuf/types/known/timestamppb"
	corev1 "k8s.io/api/core/v1"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
)

// Values of the pods map, as in connections.bpf.c.
const (
	watch  uint32 = 1
	ignore uint32 = 2
)

const (
	reconcileEvery = 100 * time.Millisecond // fast enough to find a pod's cgroup before its app starts
	refreshEvery   = 15 * time.Second
	missingAfter   = 30 * time.Second
	keepPod        = time.Minute // events may still be queued when a pod is deleted
)

// Sensor watches the connections of one namespace's pods on one node.
type Sensor struct {
	Config
	pass     guard.Pass
	kubepods string
	objs     connectionsObjects
	links    []link.Link
	reader   *ringbuf.Reader

	mu      sync.Mutex
	base    routes // from the cluster
	routes  routes // base with the namespace added
	byID    map[uint64]*podCgroup
	byUID   map[string]*podCgroup
	missing map[string]time.Time
	lost    uint64
}

type podCgroup struct {
	id         uint64
	dir        string
	verdict    uint32
	pod        *corev1.Pod
	containers map[uint64]string // cgroup ID to container name
}

// New loads and attaches the programs. They record nothing until Run starts.
func New(pass guard.Pass, c Config) (*Sensor, error) {
	if err := c.check(pass); err != nil {
		return nil, err
	}
	kubepods, err := findKubepods(c.CgroupRoot)
	if err != nil {
		return nil, err
	}
	id, err := cgroupID(kubepods)
	if err != nil {
		return nil, err
	}
	if err := rlimit.RemoveMemlock(); err != nil {
		return nil, err
	}
	spec, err := loadConnections()
	if err != nil {
		return nil, err
	}
	if err := spec.Variables["kubepods_cgroup"].Set(id); err != nil {
		return nil, err
	}
	if c.ringBytes > 0 {
		spec.Maps["events"].MaxEntries = c.ringBytes
	}
	s := &Sensor{Config: c, pass: pass, kubepods: kubepods,
		byID: map[uint64]*podCgroup{}, byUID: map[string]*podCgroup{}, missing: map[string]time.Time{}}
	if err := spec.LoadAndAssign(&s.objs, nil); err != nil {
		return nil, fmt.Errorf("cannot load the eBPF programs (they need root or CAP_BPF, CAP_PERFMON and CAP_NET_ADMIN): %w", err)
	}
	if err := s.attach(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *Sensor) attach() error {
	for _, c := range []struct {
		program *ebpf.Program
		to      ebpf.AttachType
	}{{s.objs.Connect4, ebpf.AttachCGroupInet4Connect}, {s.objs.Connect6, ebpf.AttachCGroupInet6Connect}} {
		l, err := link.AttachCgroup(link.CgroupOptions{Path: s.kubepods, Attach: c.to, Program: c.program})
		if err != nil {
			return fmt.Errorf("cannot attach to %s: %w", s.kubepods, err)
		}
		s.links = append(s.links, l)
	}
	for _, p := range []*ebpf.Program{s.objs.Udp4Send, s.objs.Udp6Send} {
		l, err := link.AttachTracing(link.TracingOptions{Program: p})
		if err != nil {
			return fmt.Errorf("cannot attach to the UDP send functions: %w", err)
		}
		s.links = append(s.links, l)
	}
	var err error
	s.reader, err = ringbuf.NewReader(s.objs.Events)
	return err
}

func (s *Sensor) close() {
	for _, l := range s.links {
		_ = l.Close()
	}
	if s.reader != nil {
		_ = s.reader.Close()
	}
	_ = s.objs.Close()
}

// Run records until ctx ends.
func (s *Sensor) Run(ctx context.Context) error {
	defer s.close()
	var err error
	if s.base, err = s.clusterRoutes(ctx); err != nil {
		return err
	}
	s.reconcile()
	if err := s.Link.Register(ctx); err != nil {
		return err
	}
	if err := s.objs.Enabled.Set(uint32(1)); err != nil {
		return err
	}
	slog.Info("watching connections", "namespace", s.pass.Namespace(), "node", s.Node, "cgroup", s.kubepods)

	var background, reading sync.WaitGroup
	background.Go(func() { s.Link.Heartbeat(ctx) })
	background.Go(func() { s.keepUp(ctx) })
	reading.Go(s.read)

	<-ctx.Done()
	background.Wait()
	_ = s.objs.Enabled.Set(uint32(0))
	_ = s.reader.Flush() // read returns after what is already in the buffer
	reading.Wait()
	s.countLost()
	return context.Cause(ctx)
}

// keepUp follows pods as they come and go.
func (s *Sensor) keepUp(ctx context.Context) {
	tick := time.NewTicker(reconcileEvery)
	defer tick.Stop()
	refresh := time.Now().Add(refreshEvery)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if time.Now().After(refresh) {
			base, err := s.clusterRoutes(ctx)
			if err != nil {
				slog.Warn("keeping the old cluster addresses", "error", err)
			} else {
				s.mu.Lock()
				s.base = base
				s.mu.Unlock()
			}
			refresh = time.Now().Add(refreshEvery)
		}
		s.reconcile()
		s.countLost()
	}
}

// countLost passes on how many events didn't fit in the ring buffer.
func (s *Sensor) countLost() {
	var perCPU []uint64
	if err := s.objs.Lost.Lookup(uint32(0), &perCPU); err != nil {
		slog.Warn("cannot read the lost event counter", "error", err)
		return
	}
	var total uint64
	for _, n := range perCPU {
		total += n
	}
	if total > s.lost {
		s.Link.Drop(total - s.lost)
		s.lost = total
	}
}

// reconcile tells the kernel which cgroups belong to the guarded namespace.
func (s *Sensor) reconcile() {
	pods, services := s.Pods.All(), s.Pods.Services()
	var proxy *corev1.Service
	for _, svc := range services {
		if svc.Name == s.ProxyService {
			proxy = svc
		}
	}
	var proxyPods []*corev1.Pod
	isProxy := map[string]bool{}
	if proxy != nil {
		proxyPods = s.Pods.Selected(proxy)
		for _, p := range proxyPods {
			isProxy[string(p.UID)] = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes = s.base.withNamespace(pods, services, proxy, proxyPods)

	var dirs map[string]string // read only when needed
	present := map[string]bool{}
	for _, pod := range pods {
		if !s.pass.Allows(pod.Namespace) || s.Node != "" && pod.Spec.NodeName != s.Node ||
			pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		uid := string(pod.UID)
		present[uid] = true
		verdict := watch
		if isProxy[uid] {
			verdict = ignore
		}
		if c, ok := s.byUID[uid]; ok {
			c.pod = pod
			if c.verdict != verdict && s.objs.Pods.Put(c.id, verdict) == nil {
				c.verdict = verdict
			}
			continue
		}
		if dirs == nil {
			dirs = podDirs(s.kubepods)
		}
		s.add(pod, uid, verdict, dirs)
	}
	for uid, c := range s.byUID {
		if !present[uid] {
			delete(s.byUID, uid)
			_ = s.objs.Pods.Delete(c.id)
			time.AfterFunc(keepPod, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				delete(s.byID, c.id)
			})
		}
	}
	for uid := range s.missing {
		if !present[uid] {
			delete(s.missing, uid)
		}
	}
}

func (s *Sensor) add(pod *corev1.Pod, uid string, verdict uint32, dirs map[string]string) {
	name := uid
	if mirror := pod.Annotations[corev1.MirrorPodAnnotationKey]; mirror != "" {
		name = mirror // a static pod's cgroup is named after this instead of the UID
	}
	dir, ok := dirs[name]
	var id uint64
	if ok {
		var err error
		id, err = cgroupID(dir)
		ok = err == nil
	}
	if !ok {
		since, waiting := s.missing[uid]
		switch {
		case !waiting:
			s.missing[uid] = time.Now()
		case pod.Status.Phase == corev1.PodRunning && !since.IsZero() && time.Since(since) > missingAfter:
			slog.Warn("no cgroup found for a running pod, so its connections are not recorded", "pod", pod.Name)
			s.Link.Drop(1) // makes the report incomplete
			s.missing[uid] = time.Time{}
		}
		return
	}
	delete(s.missing, uid)
	c := &podCgroup{id: id, dir: dir, verdict: verdict, pod: pod, containers: map[uint64]string{}}
	s.byID[id], s.byUID[uid] = c, c
	if err := s.objs.Pods.Put(id, verdict); err != nil {
		slog.Warn("cannot watch a pod", "pod", pod.Name, "error", err)
		s.Link.Drop(1)
		return
	}
	// Connections made before the pod was recognised were counted, not recorded.
	var early uint64
	if s.objs.Unclassified.LookupAndDelete(id, &early) == nil && verdict == watch {
		slog.Warn("a pod connected before it was recognised", "pod", pod.Name, "connections", early)
		s.Link.Drop(early)
	}
}

func (s *Sensor) read() {
	for {
		record, err := s.reader.Read()
		if err != nil {
			if !errors.Is(err, ringbuf.ErrFlushed) && !errors.Is(err, ringbuf.ErrClosed) {
				slog.Error("cannot read events", "error", err)
				s.Link.Drop(1)
			}
			return
		}
		var e connectionsEvent
		if err := binary.Read(bytes.NewReader(record.RawSample), binary.NativeEndian, &e); err != nil {
			s.Link.Drop(1)
			continue
		}
		s.handle(e)
	}
}

func (s *Sensor) handle(e connectionsEvent) {
	s.mu.Lock()
	c, ok := s.byID[e.PodCgroup]
	if !ok {
		s.mu.Unlock()
		s.Link.Drop(1)
		return
	}
	container := s.container(c, e.Cgroup)
	pod := c.pod
	ip := netip.AddrFrom16(e.Addr).Unmap()
	route, host := s.routes.find(ip)
	s.mu.Unlock()

	protocol := "tcp"
	if e.Protocol == 17 {
		protocol = "udp"
	}
	source := s.Pods.Source(context.Background(), pod)
	level := slog.LevelDebug
	if route == pb.Route_ROUTE_DIRECT {
		level = slog.LevelInfo
	}
	// The collector has no field for the container, so the log is where to find it.
	slog.Log(context.Background(), level, "connection", "route", strings.TrimPrefix(route.String(), "ROUTE_"),
		"workload", source.GetWorkload(), "pod", pod.Name, "container", container, "process", comm(e.Comm[:]),
		"protocol", protocol, "to", netip.AddrPortFrom(ip, e.Port).String())
	s.Link.Connection(&pb.ReportConnectionRequest{
		Source: source, Destination: &pb.Destination{Host: host, Ip: ip.String(), Port: uint32(e.Port)},
		Protocol: protocol, Route: route, StartedAt: timestamppb.Now(),
	})
}

// container names the container a cgroup belongs to. Empty if it is already gone.
func (s *Sensor) container(c *podCgroup, cgroup uint64) string {
	if name, ok := c.containers[cgroup]; ok {
		return name
	}
	path := findCgroup(c.dir, cgroup)
	if path == "" {
		return ""
	}
	name := containerName(c.pod, strings.TrimPrefix(path, c.dir))
	if name != "" {
		c.containers[cgroup] = name
	}
	return name
}

func comm(b []int8) string {
	var out []byte
	for _, c := range b {
		if c == 0 {
			break
		}
		out = append(out, byte(c)) //nolint:gosec // C chars are bytes
	}
	return strings.ToValidUTF8(string(out), "?")
}
