package main

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

// Without the label there must be no certificate, no socket and exit code 3.
func TestRefusesWithoutTheLabel(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String() // taken, so listening would fail with exit code 1 instead of 3
	defer func() { _ = l.Close() }()
	for name, reader := range map[string]func(string) (guard.NamespaceReader, error){
		"no label":       func(string) (guard.NamespaceReader, error) { return sensortest.Labels{}, nil },
		"no API access":  func(string) (guard.NamespaceReader, error) { return nil, errors.Join(guard.ErrRefused) },
		"label is false": func(string) (guard.NamespaceReader, error) { return sensortest.Labels{guard.Label: "false"}, nil },
	} {
		t.Run(name, func(t *testing.T) {
			ca := filepath.Join(t.TempDir(), "ca.crt")
			err := run(t.Context(), []string{"--namespace", "bank", "--listen", addr, "--ca-out", ca}, io.Discard, sensor.Cluster{
				Namespaces: reader,
				Client:     func(string) (kubernetes.Interface, error) { return fake.NewClientset(), nil },
			})
			if sensor.ExitCode(err) != 3 {
				t.Errorf("got %v, want exit code 3", err)
			}
			if _, err := os.Stat(ca); !os.IsNotExist(err) {
				t.Error("a certificate authority was created")
			}
		})
	}
}
