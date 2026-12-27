package sensor

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	"google.golang.org/grpc"
	"k8s.io/client-go/kubernetes"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/mtls"
)

// ErrUsage marks mistakes in the command line.
var ErrUsage = errors.New("bad flags")

// Options are the flags both sensors take.
type Options struct {
	Namespace, Kubeconfig, Collector, Instance string
	TLS                                        mtls.Files
}

// Add registers the flags.
func (o *Options) Add(fs *flag.FlagSet) {
	host, _ := os.Hostname()
	fs.StringVar(&o.Namespace, "namespace", "", "namespace to read; it must carry the test label (required)")
	fs.StringVar(&o.Kubeconfig, "kubeconfig", "", "kubeconfig file (default: in-cluster, then the usual places)")
	fs.StringVar(&o.Collector, "collector", "127.0.0.1:7443", "collector address")
	fs.StringVar(&o.TLS.CA, "tls-ca", "", "CA that signed the collector's certificate")
	fs.StringVar(&o.TLS.Cert, "tls-cert", "", "this sensor's certificate")
	fs.StringVar(&o.TLS.Key, "tls-key", "", "this sensor's key")
	fs.StringVar(&o.Instance, "instance", host, "unique name of this sensor")
}

// Parse reads args and rejects anything unexpected.
func (o *Options) Parse(fs *flag.FlagSet, args []string) error {
	switch err := fs.Parse(args); {
	case errors.Is(err, flag.ErrHelp):
		return err
	case err != nil:
		return fmt.Errorf("%w: %w", ErrUsage, err)
	case fs.NArg() > 0:
		return fmt.Errorf("%w: unexpected argument %q", ErrUsage, fs.Arg(0))
	case o.Namespace == "":
		return fmt.Errorf("%w: --namespace is required", ErrUsage)
	case o.Instance == "":
		return fmt.Errorf("%w: --instance is required", ErrUsage)
	}
	return nil
}

// Cluster is how a command reaches Kubernetes. Tests replace it.
type Cluster struct {
	Namespaces func(kubeconfig string) (guard.NamespaceReader, error)
	Client     func(kubeconfig string) (kubernetes.Interface, error)
}

// RealCluster uses the Kubernetes API.
var RealCluster = Cluster{guard.FromKubeconfig, Client}

// Session is what a sensor needs to run. Its context ends when the test label is removed.
type Session struct {
	Pass guard.Pass
	Pods *Pods
	Kube kubernetes.Interface
	Link *Link
}

// Run checks the guard before anything else, sets the session up and calls body. The
// guard keeps checking while body runs.
func Run(ctx context.Context, o Options, c Cluster, kind pb.SensorKind, body func(context.Context, Session) error) error {
	namespaces, err := c.Namespaces(o.Kubeconfig)
	if err != nil {
		return err
	}
	pass, err := guard.Check(ctx, namespaces, o.Namespace)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		if err := guard.Watch(ctx, namespaces, pass, 30*time.Second); err != nil {
			stop(err)
		}
	}()

	creds, err := mtls.Client(o.Collector, o.TLS)
	if err != nil {
		return err
	}
	kube, err := c.Client(o.Kubeconfig)
	if err != nil {
		return err
	}
	pods, err := NewPods(ctx, pass, kube)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(o.Collector, grpc.WithTransportCredentials(creds))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	link, err := NewLink(pass, conn, kind, o.Instance)
	if err != nil {
		return err
	}
	err = body(ctx, Session{pass, pods, kube, link})
	if cause := context.Cause(ctx); errors.Is(cause, guard.ErrRefused) {
		err = cause
	}
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	link.Wait(end)
	if e := link.Close(end); e != nil {
		slog.Warn("could not make the last report", "error", e)
	}
	if errors.Is(err, context.Canceled) {
		return nil // interrupted on purpose
	}
	return err
}

// ExitCode follows the contract: 0 done, 1 error, 2 bad flags, 3 refused.
func ExitCode(err error) int {
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, guard.ErrRefused):
		return 3
	case errors.Is(err, ErrUsage):
		return 2
	}
	return 1
}
