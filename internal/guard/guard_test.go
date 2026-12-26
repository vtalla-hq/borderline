package guard

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type readerFunc func() (map[string]string, error)

func (f readerFunc) Labels(context.Context, string) (map[string]string, error) { return f() }

func reader(labels map[string]string) NamespaceReader {
	return kubeReader{fake.NewClientset(&corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "bank", Labels: labels},
	})}
}

func TestCheck(t *testing.T) {
	good := map[string]string{Label: "true"}
	tests := []struct {
		name      string
		labels    map[string]string
		namespace string
		allowed   bool
	}{
		{"labelled", good, "bank", true},
		{"no labels", nil, "bank", false},
		{"empty value", map[string]string{Label: ""}, "bank", false},
		{"false", map[string]string{Label: "false"}, "bank", false},
		{"different case", map[string]string{Label: "True"}, "bank", false},
		{"similar label", map[string]string{"test-namespace": "true"}, "bank", false},
		{"namespace does not exist", good, "other", false},
		{"no namespace", good, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pass, err := Check(t.Context(), reader(tt.labels), tt.namespace)
			if pass.Valid() != tt.allowed || (err == nil) != tt.allowed {
				t.Fatalf("valid=%v err=%v, want allowed=%v", pass.Valid(), err, tt.allowed)
			}
			if err != nil && !errors.Is(err, ErrRefused) {
				t.Errorf("error does not wrap ErrRefused: %v", err)
			}
		})
	}
}

func TestCheckRefusesOnAPIError(t *testing.T) {
	boom := errors.New("connection refused")
	pass, err := Check(t.Context(), readerFunc(func() (map[string]string, error) {
		return map[string]string{Label: Value}, boom
	}), "bank")
	if pass.Valid() || !errors.Is(err, ErrRefused) || !errors.Is(err, boom) {
		t.Fatalf("valid=%v err=%v", pass.Valid(), err)
	}
}

func TestPassOnlyAllowsItsNamespace(t *testing.T) {
	pass, err := Check(t.Context(), reader(map[string]string{Label: Value}), "bank")
	if err != nil {
		t.Fatal(err)
	}
	if !pass.Allows("bank") || pass.Allows("other") || pass.Allows("") {
		t.Error("wrong namespaces allowed")
	}
	if (Pass{}).Allows("") || (Pass{}).Valid() {
		t.Error("the zero Pass allows something")
	}
}

func TestWatchStopsWhenLabelIsRemoved(t *testing.T) {
	var calls atomic.Int32
	r := readerFunc(func() (map[string]string, error) {
		if calls.Add(1) < 3 {
			return map[string]string{Label: Value}, nil
		}
		return nil, nil
	})
	err := Watch(t.Context(), r, Pass{"bank"}, time.Millisecond)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("got %v", err)
	}
}

func TestWatchToleratesTwoErrorsNotThree(t *testing.T) {
	var calls atomic.Int32
	r := readerFunc(func() (map[string]string, error) {
		// Two errors, a success, then errors for good: it must last until call 6.
		if calls.Add(1) == 3 {
			return map[string]string{Label: Value}, nil
		}
		return nil, errors.New("timeout")
	})
	if err := Watch(t.Context(), r, Pass{"bank"}, time.Millisecond); !errors.Is(err, ErrRefused) {
		t.Fatalf("got %v", err)
	}
	if n := calls.Load(); n != 6 {
		t.Errorf("stopped after %d checks, want 6", n)
	}
}

func TestWatchEndsWithContextAndNeedsAPass(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Watch(ctx, reader(nil), Pass{"bank"}, time.Hour); err != nil {
		t.Errorf("cancelled watch returned %v", err)
	}
	if err := Watch(t.Context(), reader(nil), Pass{}, time.Hour); !errors.Is(err, ErrRefused) {
		t.Errorf("zero pass: %v", err)
	}
}
