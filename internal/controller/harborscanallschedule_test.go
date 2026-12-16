package controller

import (
	"testing"

	"github.com/stretchr/testify/assert"

	harborv1alpha1 "github.com/solidDoWant/harbor-operator/api/v1alpha1"
)

func TestDesiredScanAllSchedule(t *testing.T) {
	for _, test := range []struct {
		name         string
		spec         harborv1alpha1.HarborScanAllScheduleSpec
		wantType     string
		wantSchedule string
	}{
		{name: "no type is Custom", spec: harborv1alpha1.HarborScanAllScheduleSpec{Schedule: "0 30 3 * * *"}, wantType: "Custom", wantSchedule: "0 30 3 * * *"},
		{name: "Custom keeps its schedule", spec: harborv1alpha1.HarborScanAllScheduleSpec{Type: "Custom", Schedule: "0 15 1 * * 1"}, wantType: "Custom", wantSchedule: "0 15 1 * * 1"},
		{name: "Hourly without a schedule uses Harbor's UI time", spec: harborv1alpha1.HarborScanAllScheduleSpec{Type: "Hourly"}, wantType: "Hourly", wantSchedule: "0 0 * * * *"},
		{name: "Daily without a schedule uses Harbor's UI time", spec: harborv1alpha1.HarborScanAllScheduleSpec{Type: "Daily"}, wantType: "Daily", wantSchedule: "0 0 0 * * *"},
		{name: "Weekly without a schedule uses Harbor's UI time", spec: harborv1alpha1.HarborScanAllScheduleSpec{Type: "Weekly"}, wantType: "Weekly", wantSchedule: "0 0 0 * * 0"},
		{name: "a fixed type with a schedule keeps the schedule", spec: harborv1alpha1.HarborScanAllScheduleSpec{Type: "Daily", Schedule: "0 30 3 * * *"}, wantType: "Daily", wantSchedule: "0 30 3 * * *"},
	} {
		t.Run(test.name, func(t *testing.T) {
			scheduleType, schedule := desiredScanAllSchedule(&harborv1alpha1.HarborScanAllSchedule{Spec: test.spec})
			assert.Equal(t, test.wantType, scheduleType)
			assert.Equal(t, test.wantSchedule, schedule)
		})
	}
}

func TestScanAllScheduleDeletionPolicy(t *testing.T) {
	connectionWith := func(policy harborv1alpha1.DeletionPolicy) *harborv1alpha1.HarborConnection {
		return &harborv1alpha1.HarborConnection{Spec: harborv1alpha1.HarborConnectionSpec{Defaults: harborv1alpha1.ConnectionDefaults{DeletionPolicy: policy}}}
	}

	for _, test := range []struct {
		name       string
		policy     harborv1alpha1.DeletionPolicy
		connection *harborv1alpha1.HarborConnection
		want       harborv1alpha1.DeletionPolicy
	}{
		{name: "the resource's policy wins over the connection's", policy: harborv1alpha1.DeletionPolicyDelete, connection: connectionWith(harborv1alpha1.DeletionPolicyOrphan), want: harborv1alpha1.DeletionPolicyDelete},
		{name: "the resource's Orphan wins over the connection's Delete", policy: harborv1alpha1.DeletionPolicyOrphan, connection: connectionWith(harborv1alpha1.DeletionPolicyDelete), want: harborv1alpha1.DeletionPolicyOrphan},
		{name: "no policy takes the connection's default", connection: connectionWith(harborv1alpha1.DeletionPolicyOrphan), want: harborv1alpha1.DeletionPolicyOrphan},
		{name: "no policy and no connection default is Delete", connection: connectionWith(""), want: harborv1alpha1.DeletionPolicyDelete},
		{name: "no policy and no connection is Delete", want: harborv1alpha1.DeletionPolicyDelete},
	} {
		t.Run(test.name, func(t *testing.T) {
			schedule := &harborv1alpha1.HarborScanAllSchedule{Spec: harborv1alpha1.HarborScanAllScheduleSpec{DeletionPolicy: test.policy}}
			assert.Equal(t, test.want, scanAllScheduleDeletionPolicy(schedule, test.connection))
		})
	}
}
