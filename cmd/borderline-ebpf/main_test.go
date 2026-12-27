package main

import (
	"errors"
	"io"
	"testing"

	"k8s.io/client-go/kubernetes"

	"github.com/vtalla-hq/borderline/internal/guard"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor"
	"github.com/vtalla-hq/borderline/internal/proxy/sensor/sensortest"
)

func TestRefusesWithoutTheLabel(t *testing.T) {
	err := run(t.Context(), []string{"--namespace", "bank"}, io.Discard, sensor.Cluster{
		Namespaces: func(string) (guard.NamespaceReader, error) { return sensortest.Labels{}, nil },
		Client: func(string) (kubernetes.Interface, error) {
			t.Error("went on after the refusal")
			return nil, errors.New("unused")
		},
	})
	if sensor.ExitCode(err) != 3 {
		t.Errorf("got %v, want exit code 3", err)
	}
}

func TestBadCIDR(t *testing.T) {
	if err := run(t.Context(), []string{"--namespace", "bank", "--cluster-cidrs", "10.0.0.0/8,x"}, io.Discard, sensor.Cluster{}); sensor.ExitCode(err) != 2 {
		t.Errorf("got %v, want exit code 2", err)
	}
}
