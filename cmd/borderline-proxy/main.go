// Command borderline-proxy is the egress proxy of a Borderline test. It decrypts the
// traffic of one labelled test namespace. Use it only on systems you control.
package main

import (
	"context"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	pb "github.com/vtalla-hq/borderline/gen/borderline/v1"
	"github.com/vtalla-hq/borderline/internal/proxy"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop) // another interrupt ends the program at once
	err := run(ctx, os.Args[1:], os.Stderr, sensor.RealCluster)
	if code := sensor.ExitCode(err); code != 0 {
		_, _ = fmt.Fprintln(os.Stderr, "borderline-proxy:", err)
		os.Exit(code)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer, cluster sensor.Cluster) error {
	var o sensor.Options
	fs := flag.NewFlagSet("borderline-proxy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o.Add(fs)
	listen := fs.String("listen", ":3128", "address the test app uses as HTTP_PROXY and HTTPS_PROXY")
	upstreamCA := fs.String("upstream-ca", "", "file with extra CAs to trust when connecting to vendors")
	caOut := fs.String("ca-out", "", "also write the run's CA certificate here (GET /ca.crt serves it too)")
	if err := o.Parse(fs, args); err != nil {
		return err
	}
	return sensor.Run(ctx, o, cluster, pb.SensorKind_SENSOR_KIND_PROXY, func(ctx context.Context, s sensor.Session) error {
		roots, err := upstreamRoots(*upstreamCA)
		if err != nil {
			return err
		}
		p, err := proxy.New(s.Pass, proxy.Config{Link: s.Link, Sources: s.Pods, UpstreamCAs: roots})
		if err != nil {
			return err
		}
		if *caOut != "" {
			if err := os.WriteFile(*caOut, p.CA(), 0o644); err != nil { //nolint:gosec // a public certificate
				return err
			}
		}
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", *listen)
		if err != nil {
			return err
		}
		slog.Info("proxy listening", "address", l.Addr().String(), "namespace", s.Pass.Namespace())
		return p.Run(ctx, l)
	})
}

func upstreamRoots(file string) (*x509.CertPool, error) {
	roots, err := x509.SystemCertPool()
	if err != nil || file == "" {
		return roots, err
	}
	pem, err := os.ReadFile(file) //nolint:gosec // the user names the file
	if err != nil {
		return nil, err
	}
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("no certificate in %s", file)
	}
	return roots, nil
}
