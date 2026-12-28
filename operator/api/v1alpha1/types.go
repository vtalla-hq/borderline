// Package v1alpha1 defines the ResidencyTest resource.
// +kubebuilder:object:generate=true
// +groupName=borderline.vtalla-hq.github.io
package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// GroupVersion is the API group and version.
var GroupVersion = schema.GroupVersion{Group: "borderline.vtalla-hq.github.io", Version: "v1alpha1"}

// AddToScheme registers the types.
func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &ResidencyTest{}, &ResidencyTestList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}

// ResidencyTest runs one Borderline test and keeps its verdict. It runs once; to test
// again, create another one.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=rt
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.spec.targetNamespace`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Verdict",type=string,JSONPath=`.status.verdict`
// +kubebuilder:printcolumn:name="New leaks",type=integer,JSONPath=`.status.newLeaks`
// +kubebuilder:printcolumn:name="Unreadable",type=integer,JSONPath=`.status.unreadable`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="size(self.metadata.name) <= 52",message="name must be at most 52 characters"
type ResidencyTest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ResidencyTestSpec   `json:"spec"`
	Status ResidencyTestStatus `json:"status,omitempty"`
}

// ResidencyTestSpec says what to test. It can't be changed after creation, so the status
// always describes the spec beside it.
//
// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec is immutable; create another ResidencyTest"
// +kubebuilder:validation:XValidation:rule="has(self.driver) != has(self.duration)",message="set exactly one of driver and duration"
type ResidencyTestSpec struct {
	// The namespace under test. A person must have labelled it
	// borderline.vtalla-hq.github.io/test-namespace=true.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	TargetNamespace string `json:"targetNamespace"`

	// How many fake people to create.
	// +kubebuilder:default=5
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=20
	People int32 `json:"people,omitempty"`

	// How traffic is searched. plaintext only finds values sent as they are, for comparison.
	// +kubebuilder:default=decoder
	// +kubebuilder:validation:Enum=plaintext;decoder
	Matcher string `json:"matcher,omitempty"`

	// The command that plants the fake people and uses the app.
	Driver *Driver `json:"driver,omitempty"`

	// How long to watch when there is no driver, such as "10m".
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Format=duration
	Duration *metav1.Duration `json:"duration,omitempty"`

	// A ConfigMap in the same namespace as this resource, with accepted leaks in the key
	// baseline.json. Without it every leak is new.
	Baseline *corev1.LocalObjectReference `json:"baseline,omitempty"`

	// The Job is stopped after this long.
	// +kubebuilder:default=30
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1440
	TimeoutMinutes int32 `json:"timeoutMinutes,omitempty"`
}

// Driver is run by `borderline run` once the sensors are connected.
type Driver struct {
	// Image that holds the command. The Borderline image if empty.
	Image string `json:"image,omitempty"`
	// Command and arguments. No shell is added.
	// +kubebuilder:validation:MinItems=1
	Command []string `json:"command"`
	// Extra variables. BORDERLINE_PEOPLE_FILE and BORDERLINE_RUN_ID are always set.
	Env []EnvVar `json:"env,omitempty"`
}

// EnvVar is a plain name and value.
type EnvVar struct {
	// +kubebuilder:validation:MinLength=1
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// Phase says how far the test got. A finished test may still have found leaks.
type Phase string

// The phases.
const (
	Pending  Phase = "Pending"
	Running  Phase = "Running"
	Finished Phase = "Finished"
	Refused  Phase = "Refused"
	Error    Phase = "Error"
)

// ConditionFinished turns True when the test is over. Its reason is NoNewLeaks, NewLeaks,
// Incomplete, Refused or Error.
const ConditionFinished = "Finished"

// ResidencyTestStatus is what happened.
type ResidencyTestStatus struct {
	Phase   Phase  `json:"phase,omitempty"`
	Message string `json:"message,omitempty"`
	JobName string `json:"jobName,omitempty"`
	// Use it with `borderline report --run`.
	RunID string `json:"runID,omitempty"`
	// leaks_found, incomplete or no_leaks_observed. None of them means safe.
	Verdict string `json:"verdict,omitempty"`
	// The number fields are missing until a run has produced a summary.
	Leaks      *int32       `json:"leaks,omitempty"`
	NewLeaks   *int32       `json:"newLeaks,omitempty"`
	Unreadable *int32       `json:"unreadable,omitempty"`
	ExitCode   *int32       `json:"exitCode,omitempty"`
	StartedAt  *metav1.Time `json:"startedAt,omitempty"`
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ResidencyTestList is a list of tests.
//
// +kubebuilder:object:root=true
type ResidencyTestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ResidencyTest `json:"items"`
}
