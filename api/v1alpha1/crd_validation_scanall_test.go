//go:build integration

package v1alpha1_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/solidDoWant/harbor-operator/api/v1alpha1"
)

func scanAllSchedule(name string, mutate func(*v1alpha1.HarborScanAllSchedule)) *v1alpha1.HarborScanAllSchedule {
	obj := &v1alpha1.HarborScanAllSchedule{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: v1alpha1.HarborScanAllScheduleSpec{
			ConnectionRef: v1alpha1.ObjectReference{Name: "conn"},
			Schedule:      "0 30 3 * * *",
		},
	}
	if mutate != nil {
		mutate(obj)
	}

	return obj
}

func TestScanAllScheduleCRDValidation(t *testing.T) {
	kubeClient := newClient(t)

	tests := map[string]struct {
		object   *v1alpha1.HarborScanAllSchedule
		rejected bool
	}{
		"custom with a cron expression": {object: scanAllSchedule("scan-custom", nil)},
		"daily without a cron expression": {object: scanAllSchedule("scan-daily", func(s *v1alpha1.HarborScanAllSchedule) {
			s.Spec.Type = v1alpha1.ScanAllScheduleDaily
			s.Spec.Schedule = ""
		})},
		"no type and no cron expression": {rejected: true, object: scanAllSchedule("scan-empty", func(s *v1alpha1.HarborScanAllSchedule) { s.Spec.Schedule = "" })},
		"custom without a cron expression": {rejected: true, object: scanAllSchedule("scan-custom-empty", func(s *v1alpha1.HarborScanAllSchedule) {
			s.Spec.Type = v1alpha1.ScanAllScheduleCustom
			s.Spec.Schedule = ""
		})},
		"unknown type": {rejected: true, object: scanAllSchedule("scan-type", func(s *v1alpha1.HarborScanAllSchedule) { s.Spec.Type = "Manual" })},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := kubeClient.Create(t.Context(), tc.object)
			if tc.rejected {
				require.Error(t, err)
				require.True(t, apierrors.IsInvalid(err), err.Error())

				return
			}

			require.NoError(t, err)
		})
	}

	t.Run("type defaults to Custom", func(t *testing.T) {
		obj := scanAllSchedule("scan-default", nil)
		require.NoError(t, kubeClient.Create(t.Context(), obj))
		assert.Equal(t, v1alpha1.ScanAllScheduleCustom, obj.Spec.Type)
	})

	t.Run("connection reference is immutable", func(t *testing.T) {
		obj := scanAllSchedule("scan-imm", nil)
		require.NoError(t, kubeClient.Create(t.Context(), obj))
		obj.Spec.ConnectionRef.Name = "other"
		require.True(t, apierrors.IsInvalid(kubeClient.Update(t.Context(), obj)))
	})
}
