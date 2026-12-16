//go:build integration

package controller_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	eventsv1 "k8s.io/api/events/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	harborv1alpha1 "github.com/solidDoWant/harbor-operator/api/v1alpha1"
	"github.com/solidDoWant/harbor-operator/internal/harbor"
	"github.com/solidDoWant/harbor-operator/test/harborfixture"
)

func newScanAllSchedule(namespace, name string, connection *harborv1alpha1.HarborConnection) *harborv1alpha1.HarborScanAllSchedule {
	return &harborv1alpha1.HarborScanAllSchedule{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec: harborv1alpha1.HarborScanAllScheduleSpec{
			ConnectionRef:  harborv1alpha1.ObjectReference{Namespace: connection.Namespace, Name: connection.Name},
			Schedule:       "0 30 3 * * *",
			ResyncInterval: &metav1.Duration{Duration: 2 * time.Second},
		},
	}
}

func awaitScanAllSchedule(t *testing.T, cl client.Client, key client.ObjectKey, status metav1.ConditionStatus, reason string) *harborv1alpha1.HarborScanAllSchedule {
	t.Helper()

	schedule := &harborv1alpha1.HarborScanAllSchedule{}

	require.Eventually(t, func() bool {
		if err := cl.Get(t.Context(), key, schedule); err != nil {
			return false
		}

		condition := meta.FindStatusCondition(schedule.Status.Conditions, harborv1alpha1.ConditionReady)

		return condition != nil && condition.Status == status && condition.Reason == reason && condition.ObservedGeneration == schedule.Generation
	}, projectWait, 200*time.Millisecond, "waiting for Ready=%s %s, have %+v", status, reason, schedule.Status.Conditions)

	return schedule
}

// awaitScanAllScheduleGone waits until the resource no longer exists, so its finalizer has run.
func awaitScanAllScheduleGone(t *testing.T, cl client.Client, key client.ObjectKey, message string) {
	t.Helper()

	require.Eventually(t, func() bool {
		return apierrors.IsNotFound(cl.Get(t.Context(), key, &harborv1alpha1.HarborScanAllSchedule{}))
	}, projectWait, 200*time.Millisecond, message)
}

func awaitHarborScanAllSchedule(t *testing.T, admin *harbor.Client, scheduleType, cron string) {
	t.Helper()

	var current *harbor.ScanAllSchedule

	require.Eventually(t, func() bool {
		var err error

		current, err = admin.GetScanAllSchedule(t.Context())

		return err == nil && current != nil && current.Type == scheduleType && current.Cron == cron
	}, projectWait, 200*time.Millisecond, "waiting for Harbor's scan-all schedule %s %q, have %+v", scheduleType, cron, current)
}

// awaitEventNote waits for an event of the reason on the object whose note contains the text.
func awaitEventNote(t *testing.T, cl client.Client, object client.Object, reason, text string) {
	t.Helper()

	require.Eventually(t, func() bool {
		var list eventsv1.EventList
		if err := cl.List(t.Context(), &list, client.InNamespace(object.GetNamespace())); err != nil {
			return false
		}

		for _, event := range list.Items {
			if event.Regarding.UID == object.GetUID() && event.Reason == reason && strings.Contains(event.Note, text) {
				return true
			}
		}

		return false
	}, projectWait, 200*time.Millisecond, "waiting for a %s event saying %q", reason, text)
}

func logEvents(t *testing.T, cl client.Client, namespace string) {
	t.Helper()

	// The recorder writes events asynchronously.
	time.Sleep(2 * time.Second)

	var list eventsv1.EventList
	require.NoError(t, cl.List(t.Context(), &list, client.InNamespace(namespace)))

	for _, event := range list.Items {
		t.Logf("event %s %s/%s %s: %s", event.CreationTimestamp, event.Regarding.Kind, event.Regarding.Name, event.Reason, event.Note)
	}
}

func updateScanAllSchedule(t *testing.T, cl client.Client, key client.ObjectKey, change func(*harborv1alpha1.HarborScanAllSchedule)) {
	t.Helper()

	require.Eventually(t, func() bool {
		schedule := &harborv1alpha1.HarborScanAllSchedule{}
		if err := cl.Get(t.Context(), key, schedule); err != nil {
			return false
		}

		change(schedule)

		return cl.Update(t.Context(), schedule) == nil
	}, 10*time.Second, 100*time.Millisecond)
}

// Not parallel: a Harbor has one scan-all schedule, so every step here changes Harbor-wide state, and the steps build
// on each other.
func TestScanAllScheduleIsSetCorrectedAndRemoved(t *testing.T) {
	instance := harborfixture.FromEnv(t)
	admin, err := harbor.NewClient(harbor.ConnectionConfig{URL: instance.URL, Username: instance.Username, Password: instance.Password})
	require.NoError(t, err)

	t.Cleanup(func() { _ = admin.DeleteScanAllSchedule(context.Background()) })

	cl := startOperator(t)
	namespace := newNamespace(t, cl, "scanall")
	connection := readyConnection(t, cl, instance, namespace, nil)

	// A schedule set in Harbor's UI before the resource exists.
	require.NoError(t, admin.UpdateScanAllSchedule(t.Context(), "Weekly", "0 0 0 * * 0"))

	schedule := newScanAllSchedule(namespace, "nightly", connection)
	key := client.ObjectKeyFromObject(schedule)

	t.Run("replaces the schedule Harbor has", func(t *testing.T) {
		require.NoError(t, cl.Create(t.Context(), schedule))

		ready := awaitScanAllSchedule(t, cl, key, metav1.ConditionTrue, harborv1alpha1.ReasonReady)
		awaitHarborScanAllSchedule(t, admin, harborv1alpha1.ScanAllScheduleCustom, "0 30 3 * * *")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)
		assert.Equal(t, current.ID, ready.Status.ScheduleID)
		assert.NotEmpty(t, ready.Status.HarborKey)
	})

	t.Run("puts back a change made in Harbor", func(t *testing.T) {
		before := driftCorrections(t, "HarborScanAllSchedule")

		require.NoError(t, admin.UpdateScanAllSchedule(t.Context(), "Hourly", "0 0 * * * *"))

		awaitHarborScanAllSchedule(t, admin, harborv1alpha1.ScanAllScheduleCustom, "0 30 3 * * *")
		awaitEvent(t, cl, schedule, harborv1alpha1.EventReasonUpdated)
		assert.Eventually(t, func() bool { return driftCorrections(t, "HarborScanAllSchedule") > before }, projectWait, 200*time.Millisecond)
	})

	t.Run("sets Harbor's UI time for a fixed type without a cron expression", func(t *testing.T) {
		updateScanAllSchedule(t, cl, key, func(schedule *harborv1alpha1.HarborScanAllSchedule) {
			schedule.Spec.Type = harborv1alpha1.ScanAllScheduleDaily
			schedule.Spec.Schedule = ""
		})

		awaitScanAllSchedule(t, cl, key, metav1.ConditionTrue, harborv1alpha1.ReasonReady)
		awaitHarborScanAllSchedule(t, admin, harborv1alpha1.ScanAllScheduleDaily, "0 0 0 * * *")
	})

	t.Run("sets the schedule again after it is removed in Harbor", func(t *testing.T) {
		require.NoError(t, admin.DeleteScanAllSchedule(t.Context()))

		awaitHarborScanAllSchedule(t, admin, harborv1alpha1.ScanAllScheduleDaily, "0 0 0 * * *")
		awaitEvent(t, cl, schedule, harborv1alpha1.EventReasonRecreated)
	})

	t.Run("a second resource for the same Harbor conflicts and changes nothing", func(t *testing.T) {
		second := newScanAllSchedule(namespace, "second", connection)
		second.Spec.Schedule = "0 15 1 * * *"
		require.NoError(t, cl.Create(t.Context(), second))

		conflicted := awaitScanAllSchedule(t, cl, client.ObjectKeyFromObject(second), metav1.ConditionFalse, harborv1alpha1.ReasonConflict)
		assert.Zero(t, conflicted.Status.ScheduleID)

		require.NoError(t, cl.Delete(t.Context(), second))
		awaitScanAllScheduleGone(t, cl, client.ObjectKeyFromObject(second), "the conflicting schedule should be released")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)
		require.NotNil(t, current, "deleting the conflicting resource must leave the owner's schedule")
		assert.Equal(t, "0 0 0 * * *", current.Cron)
	})

	t.Run("a resource that recorded an ID but is not the owner leaves the owner's schedule on deletion", func(t *testing.T) {
		owner := &harborv1alpha1.HarborScanAllSchedule{}
		require.NoError(t, cl.Get(t.Context(), key, owner))
		require.NotZero(t, owner.Status.ScheduleID)

		stale := newScanAllSchedule(namespace, "stale", connection)
		stale.Spec.Schedule = "0 20 2 * * *"
		require.NoError(t, cl.Create(t.Context(), stale))

		staleKey := client.ObjectKeyFromObject(stale)
		awaitScanAllSchedule(t, cl, staleKey, metav1.ConditionFalse, harborv1alpha1.ReasonConflict)

		// An ID recorded earlier, for example by a resource that owned the schedule before an older one was restored
		// from a backup. The older resource with an ID is the owner, so this one must not remove the schedule.
		require.Eventually(t, func() bool {
			current := &harborv1alpha1.HarborScanAllSchedule{}
			if err := cl.Get(t.Context(), staleKey, current); err != nil {
				return false
			}

			current.Status.ScheduleID = owner.Status.ScheduleID

			return cl.Status().Update(t.Context(), current) == nil
		}, 10*time.Second, 100*time.Millisecond)

		require.NoError(t, cl.Get(t.Context(), staleKey, stale))
		require.NoError(t, cl.Delete(t.Context(), stale))
		awaitScanAllScheduleGone(t, cl, staleKey, "the non-owner should be released")
		awaitEventNote(t, cl, stale, harborv1alpha1.EventReasonOrphaned, "another resource owns it")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)
		require.NotNil(t, current, "deleting a resource that is not the owner must leave the owner's schedule")
		assert.Equal(t, "0 0 0 * * *", current.Cron)
	})

	t.Run("a namespace the connection does not admit for Harbor-wide objects is NotAllowed", func(t *testing.T) {
		other := newNamespace(t, cl, "scanall-other")
		outsider := newScanAllSchedule(other, "outsider", connection)
		outsider.Spec.Schedule = "0 45 2 * * *"
		require.NoError(t, cl.Create(t.Context(), outsider))

		awaitScanAllSchedule(t, cl, client.ObjectKeyFromObject(outsider), metav1.ConditionFalse, harborv1alpha1.ReasonNotAllowed)

		require.NoError(t, cl.Delete(t.Context(), outsider))
		awaitScanAllScheduleGone(t, cl, client.ObjectKeyFromObject(outsider), "the outsider should be released")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)
		require.NotNil(t, current)
		assert.Equal(t, "0 0 0 * * *", current.Cron)
	})

	t.Run("deleting with the Delete policy removes the schedule", func(t *testing.T) {
		require.NoError(t, cl.Delete(t.Context(), schedule))
		awaitScanAllScheduleGone(t, cl, key, "the schedule resource should be deleted")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)

		if !assert.Nil(t, current) {
			logEvents(t, cl, namespace)
		}
	})

	t.Run("deleting with the Orphan policy leaves the schedule", func(t *testing.T) {
		orphaned := newScanAllSchedule(namespace, "orphaned", connection)
		orphaned.Spec.DeletionPolicy = harborv1alpha1.DeletionPolicyOrphan
		require.NoError(t, cl.Create(t.Context(), orphaned))
		awaitScanAllSchedule(t, cl, client.ObjectKeyFromObject(orphaned), metav1.ConditionTrue, harborv1alpha1.ReasonReady)

		require.NoError(t, cl.Delete(t.Context(), orphaned))
		awaitScanAllScheduleGone(t, cl, client.ObjectKeyFromObject(orphaned), "the orphaned schedule resource should be deleted")

		current, err := admin.GetScanAllSchedule(t.Context())
		require.NoError(t, err)
		require.NotNil(t, current)
		assert.Equal(t, "0 30 3 * * *", current.Cron)
	})
}
