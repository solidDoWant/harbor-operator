package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Scan-all schedule types: the labels Harbor's UI shows for a schedule.
const (
	ScanAllScheduleHourly = "Hourly"
	ScanAllScheduleDaily  = "Daily"
	ScanAllScheduleWeekly = "Weekly"
	ScanAllScheduleCustom = "Custom"
)

// ReasonScannerMissing is the Ready reason when Harbor refuses the scan-all schedule because it has no default scanner.
const ReasonScannerMissing = "ScannerMissing"

// HarborScanAllScheduleSpec is the desired schedule of Harbor's "scan all" job, which scans every artifact again.
// +kubebuilder:validation:XValidation:rule="self.type != 'Custom' || (has(self.schedule) && size(self.schedule) > 0)",message="schedule is required when type is Custom"
type HarborScanAllScheduleSpec struct {
	// ConnectionRef names the HarborConnection. Its systemAllowedNamespaces must admit this namespace. Immutable.
	ConnectionRef ObjectReference `json:"connectionRef"`
	// Type is the label Harbor shows for the schedule. Hourly, Daily and Weekly run at the times Harbor's UI uses for
	// them unless schedule is set.
	// +kubebuilder:validation:Enum=Hourly;Daily;Weekly;Custom
	// +kubebuilder:default=Custom
	// +optional
	Type string `json:"type,omitempty"`
	// Schedule is a Harbor cron expression with six fields (seconds first), for example "0 30 3 * * *" for 03:30 every
	// day. Required when type is Custom. Harbor checks the value.
	// +kubebuilder:validation:MaxLength=255
	// +optional
	Schedule string `json:"schedule,omitempty"`
	// DeletionPolicy empty means the connection's default. Delete and DeleteWithContents remove the schedule from
	// Harbor; Orphan leaves it.
	// +optional
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`
	// ResyncInterval empty means the connection's default.
	// +optional
	ResyncInterval *metav1.Duration `json:"resyncInterval,omitempty"`
}

// HarborScanAllScheduleStatus is the observed state of a HarborScanAllSchedule.
type HarborScanAllScheduleStatus struct {
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ScheduleID is Harbor's ID of the schedule this resource last wrote. Harbor gives the schedule a new ID on every
	// change.
	// +optional
	ScheduleID int64 `json:"scheduleID,omitempty"`
	// HarborKey is the Harbor identity and object type this resource claims. A Harbor has one scan-all schedule.
	// +optional
	HarborKey string `json:"harborKey,omitempty"`
	// CreatePending is set just before the operator first writes the schedule to Harbor, and cleared once the ID is
	// recorded or Harbor refuses the write.
	// +optional
	CreatePending *metav1.Time `json:"createPending,omitempty"`
	// ObservedGeneration is the last generation reconciled.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=harbor,shortName=hscan
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Schedule",type=string,JSONPath=`.spec.schedule`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.spec.connectionRef == oldSelf.spec.connectionRef",message="spec.connectionRef is immutable"

// HarborScanAllSchedule is the schedule of Harbor's "scan all" job. A Harbor has one, so one resource per Harbor owns
// it.
type HarborScanAllSchedule struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   HarborScanAllScheduleSpec   `json:"spec"`
	Status HarborScanAllScheduleStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// HarborScanAllScheduleList is a list of HarborScanAllSchedule.
type HarborScanAllScheduleList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []HarborScanAllSchedule `json:"items"`
}
