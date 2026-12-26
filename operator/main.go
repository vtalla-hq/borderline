// Command operator runs the ResidencyTests of one namespace.
package main

import (
	"flag"
	"fmt"
	"os"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/vtalla-hq/borderline/operator/api/v1alpha1"
	"github.com/vtalla-hq/borderline/operator/internal/controller"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "operator:", err)
		os.Exit(1)
	}
}

func run() error {
	var c controller.Config
	namespace := flag.String("namespace", "", "namespace whose ResidencyTests to run (required)")
	health := flag.String("health-address", ":8081", "address for /healthz and /readyz")
	flag.StringVar(&c.Image, "borderline-image", "", "image with the borderline command (required)")
	flag.StringVar(&c.ServiceAccount, "service-account", "borderline-collector", "service account of the test Jobs")
	flag.StringVar(&c.DatabaseSecret, "database-secret", "borderline-database", "secret with the PostgreSQL URL in key url")
	flag.StringVar(&c.TLSSecret, "tls-secret", "borderline-collector-tls", "secret with the collector's certificate")
	flag.Parse()
	if *namespace == "" || c.Image == "" {
		return fmt.Errorf("--namespace and --borderline-image are required")
	}
	ctrl.SetLogger(zap.New())

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			return err
		}
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		return err
	}
	m, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme,
		Cache:  cache.Options{DefaultNamespaces: map[string]cache.Config{*namespace: {}}},
		Client: client.Options{Cache: &client.CacheOptions{
			DisableFor: []client.Object{&batchv1.Job{}, &corev1.Pod{}, &corev1.Namespace{}}}},
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: *health,
	})
	if err != nil {
		return err
	}
	for _, add := range []func(string, healthz.Checker) error{m.AddHealthzCheck, m.AddReadyzCheck} {
		if err := add("ping", healthz.Ping); err != nil {
			return err
		}
	}
	if err := (&controller.Reconciler{Client: m.GetClient(), Config: c}).SetupWithManager(m); err != nil {
		return err
	}
	return m.Start(ctrl.SetupSignalHandler())
}
