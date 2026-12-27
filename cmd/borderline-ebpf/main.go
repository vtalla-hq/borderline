// Command borderline-ebpf records the outbound connections of one labelled test
// namespace on one node. Use it only on systems you control.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/ebpf"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // another interrupt ends the program at once
	err := run(ctx, os.Args[1:], os.Stderr, sensor.RealCluster)
	if code := sensor.ExitCode(err); code != 0 {
		_, _ = fmt.Fprintln(os.Stderr, "borderline-ebpf:", err)
		os.Exit(code)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer, cluster sensor.Cluster) error {
	var o sensor.Options
	var c ebpf.Config
	fs := flag.NewFlagSet("borderline-ebpf", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o.Add(fs)
	fs.StringVar(&c.Node, "node", os.Getenv("NODE_NAME"), "only watch pods on this node (default $NODE_NAME)")
	fs.StringVar(&c.CgroupRoot, "cgroup-root", "/sys/fs/cgroup", "where the node's cgroup v2 tree is mounted")
	fs.StringVar(&c.ProxyService, "proxy-service", "borderline-proxy", "Service of the egress proxy, in the test namespace")
	fs.Func("cluster-cidrs", "extra ranges inside the cluster, separated by commas", func(v string) error {
		for _, s := range list(v) {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return err
			}
			c.ClusterCIDRs = append(c.ClusterCIDRs, p.Masked())
		}
		return nil
	})
	fs.Func("external-namespaces", "namespaces with fake vendors, to be treated as outside the cluster, separated by commas", func(v string) error {
		c.ExternalNamespaces = append(c.ExternalNamespaces, list(v)...)
		return nil
	})
	if err := o.Parse(fs, args); err != nil {
		return err
	}
	return sensor.Run(ctx, o, cluster, pb.SensorKind_SENSOR_KIND_EBPF, func(ctx context.Context, s sensor.Session) error {
		c.Link, c.Pods, c.Kube = s.Link, s.Pods, s.Kube
		probe, err := ebpf.New(s.Pass, c)
		if err != nil {
			return err
		}
		return probe.Run(ctx)
	})
}

func list(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
}
