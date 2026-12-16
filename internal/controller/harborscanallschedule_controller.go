package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	harborv1alpha1 "github.com/solidDoWant/harbor-operator/api/v1alpha1"
	"github.com/solidDoWant/harbor-operator/internal/access"
	"github.com/solidDoWant/harbor-operator/internal/harbor"
	"github.com/solidDoWant/harbor-operator/internal/ownership"
)

const (
	// ScanAllScheduleFinalizer keeps a HarborScanAllSchedule until Harbor's scan-all schedule has been dealt with.
	ScanAllScheduleFinalizer = "harbor.soliddowant.dev/scan-all-schedule"

	// ScanAllScheduleConnectionIndex finds the scan-all schedules that use a connection. Its value is "namespace/name".
	ScanAllScheduleConnectionIndex = "spec.connectionRef"

	scanAllScheduleWhat = "scan-all schedule"
)

// scanAllDefaultCrons are the cron expressions Harbor's UI uses for its fixed schedule types.
var scanAllDefaultCrons = map[string]string{
	harborv1alpha1.ScanAllScheduleHourly: "0 0 * * * *",
	harborv1alpha1.ScanAllScheduleDaily:  "0 0 0 * * *",
	harborv1alpha1.ScanAllScheduleWeekly: "0 0 0 * * 0",
}

// HarborScanAllScheduleReconciler makes Harbor's scan-all schedule match its HarborScanAllSchedule.
type HarborScanAllScheduleReconciler struct {
	client.Client
	// Clients is the shared cache of Harbor clients.
	Clients *harbor.ClientCache
	// Recorder emits events on the resource.
	Recorder events.EventRecorder
	// WatchNamespaces lists the namespaces the operator watches; empty means all. A reference into any other
	// namespace is not admitted.
	WatchNamespaces access.WatchedNamespaces
	// Wakeups receives the connection when a Harbor call fails as unavailable. Nil sends nothing.
	Wakeups ConnectionWakeups
}

// +kubebuilder:rbac:groups=harbor.soliddowant.dev,resources=harborscanallschedules,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=harbor.soliddowant.dev,resources=harborscanallschedules/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=harbor.soliddowant.dev,resources=harborscanallschedules/finalizers,verbs=update

// SetupWithManager registers the reconciler with its watches: connections, namespaces and the other claimants of the
// same Harbor's schedule.
func (r *HarborScanAllScheduleReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&harborv1alpha1.HarborScanAllSchedule{}).
		Watches(&harborv1alpha1.HarborConnection{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			return r.scheduleRequests(ctx, client.MatchingFields{ScanAllScheduleConnectionIndex: client.ObjectKeyFromObject(object).String()})
		})).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, object client.Object) []reconcile.Request {
			return r.scheduleRequests(ctx, client.InNamespace(object.GetName()))
		})).
		Watches(&harborv1alpha1.HarborScanAllSchedule{}, handler.EnqueueRequestsFromMapFunc(r.otherClaimants)).
		WithOptions(controller.Options{MaxConcurrentReconciles: 2, RateLimiter: backoffLimiter(0)}).
		Named("harborscanallschedule").
		Complete(r)
}

func (r *HarborScanAllScheduleReconciler) otherClaimants(ctx context.Context, object client.Object) []reconcile.Request {
	key := object.(*harborv1alpha1.HarborScanAllSchedule).Status.HarborKey
	if key == "" {
		return nil
	}

	self := client.ObjectKeyFromObject(object)
	requests := r.scheduleRequests(ctx, client.MatchingFields{ownership.HarborKeyField: key})

	others := requests[:0]
	for _, request := range requests {
		if request.NamespacedName != self {
			others = append(others, request)
		}
	}

	return others
}

func (r *HarborScanAllScheduleReconciler) scheduleRequests(ctx context.Context, options ...client.ListOption) []reconcile.Request {
	var schedules harborv1alpha1.HarborScanAllScheduleList
	if err := r.List(ctx, &schedules, options...); err != nil {
		return nil
	}

	requests := make([]reconcile.Request, 0, len(schedules.Items))
	for index := range schedules.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&schedules.Items[index])})
	}

	return requests
}

func scanAllScheduleConnectionKey(schedule *harborv1alpha1.HarborScanAllSchedule) types.NamespacedName {
	namespace := schedule.Spec.ConnectionRef.Namespace
	if namespace == "" {
		namespace = schedule.Namespace
	}

	return types.NamespacedName{Namespace: namespace, Name: schedule.Spec.ConnectionRef.Name}
}

// desiredScanAllSchedule is the schedule type and cron expression the spec asks for. An empty type is Custom, and a
// fixed type without a cron expression runs when Harbor's UI runs it.
func desiredScanAllSchedule(schedule *harborv1alpha1.HarborScanAllSchedule) (string, string) {
	scheduleType := schedule.Spec.Type
	if scheduleType == "" {
		scheduleType = harborv1alpha1.ScanAllScheduleCustom
	}

	cron := schedule.Spec.Schedule
	if cron == "" {
		cron = scanAllDefaultCrons[scheduleType]
	}

	return scheduleType, cron
}

// scanAllScheduleResync is the resource's resync interval: its own, else the connection's default.
func scanAllScheduleResync(schedule *harborv1alpha1.HarborScanAllSchedule, connection *harborv1alpha1.HarborConnection) time.Duration {
	if schedule.Spec.ResyncInterval != nil && schedule.Spec.ResyncInterval.Duration > 0 {
		return schedule.Spec.ResyncInterval.Duration
	}

	if connection != nil {
		return resyncInterval(connection)
	}

	return defaultResyncInterval
}

// scanAllScheduleReconcile carries what one reconcile has resolved.
type scanAllScheduleReconcile struct {
	schedule   *harborv1alpha1.HarborScanAllSchedule
	connection *harborv1alpha1.HarborConnection
	harbor     *harbor.Client
	resync     time.Duration
}

// Reconcile makes Harbor's scan-all schedule match the resource and records the result in status.
func (r *HarborScanAllScheduleReconciler) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	schedule := &harborv1alpha1.HarborScanAllSchedule{}
	if err := r.Get(ctx, request.NamespacedName, schedule); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}

	if !schedule.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, schedule)
	}

	if controllerutil.AddFinalizer(schedule, ScanAllScheduleFinalizer) {
		if err := r.Update(ctx, schedule); err != nil {
			return reconcile.Result{}, err
		}
	}

	state, result, err := r.resolve(ctx, schedule)
	if state == nil {
		return result, err
	}

	return r.sync(ctx, state)
}

// systemAdmitted reports whether the connection's systemAllowedNamespaces admits the namespace.
func (r *HarborScanAllScheduleReconciler) systemAdmitted(ctx context.Context, connection *harborv1alpha1.HarborConnection, namespace string) (bool, error) {
	return access.Admits(ctx, r.Client, connection.Spec.SystemAllowedNamespaces, connection.Namespace, namespace)
}

// resolve finds and admits the connection, gets a Harbor client and checks ownership. It returns nil state when the
// reconcile ends here, with the result to return.
func (r *HarborScanAllScheduleReconciler) resolve(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule) (*scanAllScheduleReconcile, reconcile.Result, error) {
	resync := scanAllScheduleResync(schedule, nil)

	stop := func(reason, message string) (*scanAllScheduleReconcile, reconcile.Result, error) {
		return nil, reconcile.Result{RequeueAfter: resync}, r.setReady(ctx, schedule, metav1.ConditionFalse, reason, message)
	}

	key := scanAllScheduleConnectionKey(schedule)
	connection := &harborv1alpha1.HarborConnection{}

	if !r.WatchNamespaces.Watches(key.Namespace) {
		message := access.NotWatchedMessage(key.Namespace)
		r.setReferenceResolved(schedule, metav1.ConditionFalse, harborv1alpha1.ReasonNotAllowed, message)

		return stop(harborv1alpha1.ReasonNotAllowed, message)
	}

	if err := r.Get(ctx, key, connection); err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, reconcile.Result{}, err
		}

		message := fmt.Sprintf("HarborConnection %s not found", key)
		r.setReferenceResolved(schedule, metav1.ConditionFalse, harborv1alpha1.ReasonNotFound, message)

		return stop(harborv1alpha1.ReasonNotFound, message)
	}

	resync = scanAllScheduleResync(schedule, connection)

	admitted, err := r.systemAdmitted(ctx, connection, schedule.Namespace)
	if err != nil {
		return nil, reconcile.Result{}, err
	}

	if !admitted {
		message := fmt.Sprintf("HarborConnection %s does not admit namespace %q for Harbor-wide objects", key, schedule.Namespace)
		r.setReferenceResolved(schedule, metav1.ConditionFalse, harborv1alpha1.ReasonNotAllowed, message)

		return stop(harborv1alpha1.ReasonNotAllowed, message)
	}

	r.setReferenceResolved(schedule, metav1.ConditionTrue, harborv1alpha1.ReasonReferenceResolved, "HarborConnection "+key.String()+" admits the namespace")

	identity := connection.Status.HarborIdentity
	if ready := meta.FindStatusCondition(connection.Status.Conditions, harborv1alpha1.ConditionReady); ready == nil || ready.Status != metav1.ConditionTrue || identity == "" {
		reason := harborv1alpha1.ReasonHarborUnavailable
		if ready != nil && ready.Status == metav1.ConditionFalse {
			reason = ready.Reason
		}

		return stop(reason, fmt.Sprintf("HarborConnection %s is not ready", key))
	}

	harborClient, reason, message := clientFor(ctx, r.Client, r.Clients, connection)
	if harborClient == nil {
		return stop(reason, message)
	}

	harborKey := ownership.ScanAllScheduleKey(identity)
	if schedule.Status.HarborKey != harborKey {
		// An ID recorded for another Harbor identity names nothing in this one.
		schedule.Status.ScheduleID = 0
		schedule.Status.CreatePending = nil
		schedule.Status.HarborKey = harborKey

		if err := r.updateStatus(ctx, schedule); err != nil {
			return nil, reconcile.Result{}, err
		}
	}

	owner, err := ownership.ScanAllScheduleOwner(ctx, r.Client, harborKey, r.admitted)
	if err != nil {
		return nil, reconcile.Result{}, err
	}

	if owner == nil {
		// The cache does not show this resource's claim yet.
		return nil, reconcile.Result{RequeueAfter: claimantCacheDelay}, nil
	}

	if owner.UID != schedule.UID {
		return stop(harborv1alpha1.ReasonConflict, fmt.Sprintf("the scan-all schedule of this Harbor is owned by HarborScanAllSchedule %s/%s", owner.Namespace, owner.Name))
	}

	return &scanAllScheduleReconcile{schedule: schedule, connection: connection, harbor: harborClient, resync: resync}, reconcile.Result{}, nil
}

// admitted reports whether a claimant's connection admits the claimant's namespace for Harbor-wide objects.
func (r *HarborScanAllScheduleReconciler) admitted(ctx context.Context, claimant *harborv1alpha1.HarborScanAllSchedule) (bool, error) {
	key := scanAllScheduleConnectionKey(claimant)
	if !r.WatchNamespaces.Watches(key.Namespace) {
		return false, nil
	}

	connection := &harborv1alpha1.HarborConnection{}
	if err := r.Get(ctx, key, connection); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, err
	}

	return r.systemAdmitted(ctx, connection, claimant.Namespace)
}

// sync sets Harbor's scan-all schedule when it has none and replaces it when it differs from the spec, then records
// the schedule's ID.
func (r *HarborScanAllScheduleReconciler) sync(ctx context.Context, state *scanAllScheduleReconcile) (reconcile.Result, error) {
	schedule := state.schedule
	scheduleType, cron := desiredScanAllSchedule(schedule)

	current, err := state.harbor.GetScanAllSchedule(ctx)
	if err != nil {
		return r.harborFailed(ctx, state, err)
	}

	if current == nil || current.Type != scheduleType || current.Cron != cron {
		// Without a recorded ID, the marker lets a deletion recognise a schedule this resource set before the ID
		// could be recorded.
		if schedule.Status.ScheduleID == 0 && schedule.Status.CreatePending == nil {
			schedule.Status.CreatePending = &metav1.Time{Time: time.Now().UTC().Truncate(time.Second)}

			if err := r.updateStatus(ctx, schedule); err != nil {
				return reconcile.Result{}, err
			}
		}

		// Harbor creates the schedule when it has none, so one call covers both cases.
		if err := state.harbor.UpdateScanAllSchedule(ctx, scheduleType, cron); err != nil {
			// Harbor refused, so it set nothing: a schedule set later by someone else must not pass for this one.
			if harbor.IsRefused(err) && schedule.Status.ScheduleID == 0 {
				schedule.Status.CreatePending = nil
			}

			return r.harborFailed(ctx, state, err)
		}

		r.recordWrite(schedule, current, scheduleType, cron)

		// Harbor gives the schedule a new ID on every write.
		if current, err = state.harbor.GetScanAllSchedule(ctx); err != nil {
			return r.harborFailed(ctx, state, err)
		}
	}

	if current != nil && (schedule.Status.ScheduleID != current.ID || schedule.Status.CreatePending != nil) {
		// A merge patch carries no resourceVersion, so the ID is kept even when the resource changed after it was
		// read, for example when it was deleted right after Harbor set the schedule.
		patch := client.MergeFrom(schedule.DeepCopy())

		schedule.Status.ScheduleID = current.ID
		schedule.Status.CreatePending = nil

		if err := r.Status().Patch(ctx, schedule, patch); err != nil {
			return reconcile.Result{}, err
		}
	}

	return reconcile.Result{RequeueAfter: state.resync}, r.setReady(ctx, schedule, metav1.ConditionTrue, harborv1alpha1.ReasonReady,
		"Harbor's scan-all schedule matches the spec")
}

// recordWrite records the event, and the drift metric, for a write that set Harbor's scan-all schedule. current is the
// schedule Harbor had before the write.
func (r *HarborScanAllScheduleReconciler) recordWrite(schedule *harborv1alpha1.HarborScanAllSchedule, current *harbor.ScanAllSchedule, scheduleType, cron string) {
	switch {
	case current == nil && schedule.Status.ScheduleID != 0:
		r.Recorder.Eventf(schedule, nil, corev1.EventTypeNormal, harborv1alpha1.EventReasonRecreated, "Create",
			"Set Harbor's scan-all schedule %q again after it was removed in Harbor", cron)
	case current == nil:
		recordCreated(r.Recorder, schedule, scanAllScheduleWhat, cron)
	default:
		// A schedule set before this resource claimed it is replaced, not corrected.
		if schedule.Status.ScheduleID != 0 {
			driftOf(schedule).count()
		}

		recordUpdated(r.Recorder, schedule, scanAllScheduleWhat, cron,
			fieldIf(current.Type != scheduleType, "type"), fieldIf(current.Cron != cron, "schedule"))
	}
}

// finalize runs once the resource is being deleted. It removes Harbor's scan-all schedule when the resource owns it and
// its deletion policy is Delete or DeleteWithContents, then removes the finalizer.
func (r *HarborScanAllScheduleReconciler) finalize(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule) (reconcile.Result, error) {
	if !controllerutil.ContainsFinalizer(schedule, ScanAllScheduleFinalizer) {
		return reconcile.Result{}, nil
	}

	// Without a recorded ID or a write in flight, the resource never set the schedule.
	if schedule.Status.ScheduleID == 0 && schedule.Status.CreatePending == nil {
		return reconcile.Result{}, r.releaseUntouched(ctx, schedule, "this resource never set it")
	}

	key := scanAllScheduleConnectionKey(schedule)

	if !r.WatchNamespaces.Watches(key.Namespace) {
		r.Recorder.Eventf(schedule, nil, corev1.EventTypeWarning, harborv1alpha1.ReasonNotAllowed, "Delete",
			"%s; Harbor's scan-all schedule is left in place", access.NotWatchedMessage(key.Namespace))

		return reconcile.Result{}, r.release(ctx, schedule)
	}

	connection := &harborv1alpha1.HarborConnection{}
	if err := r.Get(ctx, key, connection); err != nil {
		if !apierrors.IsNotFound(err) {
			return reconcile.Result{}, err
		}

		connection = nil
	}

	if scanAllScheduleDeletionPolicy(schedule, connection) == harborv1alpha1.DeletionPolicyOrphan {
		_, cron := desiredScanAllSchedule(schedule)
		recordOrphaned(r.Recorder, schedule, scanAllScheduleWhat, cron)

		return reconcile.Result{}, r.release(ctx, schedule)
	}

	// A connection that no longer exists admits nothing, so the schedule is left in place like any other that is not
	// admitted.
	admitted := false

	if connection != nil {
		var err error
		if admitted, err = r.systemAdmitted(ctx, connection, schedule.Namespace); err != nil {
			return reconcile.Result{}, err
		}
	}

	if !admitted {
		r.Recorder.Eventf(schedule, nil, corev1.EventTypeWarning, harborv1alpha1.ReasonNotAllowed, "Delete",
			"HarborConnection %s does not admit namespace %q; Harbor's scan-all schedule is left in place", key, schedule.Namespace)

		return reconcile.Result{}, r.release(ctx, schedule)
	}

	if reason, message := connectionNotReadyForDeletion(connection); reason != "" {
		return r.deleteFailed(ctx, schedule, reason, message)
	}

	harborClient, reason, message := clientFor(ctx, r.Client, r.Clients, connection)
	if harborClient == nil {
		return r.deleteFailed(ctx, schedule, reason, message)
	}

	harborKey := ownership.ScanAllScheduleKey(connection.Status.HarborIdentity)
	if schedule.Status.HarborKey != harborKey {
		// The claim was recorded in another Harbor; it names nothing of this resource's here.
		return reconcile.Result{}, r.releaseUntouched(ctx, schedule, "this resource's claim was recorded for another Harbor")
	}

	// Only the owner removes the schedule.
	owner, err := ownership.ScanAllScheduleOwner(ctx, r.Client, harborKey, r.admitted)
	if err != nil {
		return reconcile.Result{}, err
	}

	if owner == nil || owner.UID != schedule.UID {
		return reconcile.Result{}, r.releaseUntouched(ctx, schedule, "another resource owns it")
	}

	current, err := harborClient.GetScanAllSchedule(ctx)
	if err != nil {
		reason, _ := harbor.MapError(err)
		return r.deleteFailed(ctx, schedule, reason, err.Error())
	}

	if current == nil {
		return reconcile.Result{}, r.release(ctx, schedule)
	}

	// Without a recorded ID, Harbor's schedule is this resource's only if it was set after the resource's marker.
	if schedule.Status.ScheduleID == 0 && !isOwnCreate(schedule.Status.CreatePending, current.Created) {
		return reconcile.Result{}, r.releaseUntouched(ctx, schedule, "it was set by someone else")
	}

	if err := harborClient.DeleteScanAllSchedule(ctx); err != nil && !harbor.IsNotFound(err) {
		reason, _ := harbor.MapError(err)
		return r.deleteFailed(ctx, schedule, reason, err.Error())
	}

	// Harbor can answer 404 while it stops the job of a schedule it has just set, and then keeps the schedule, so the
	// schedule counts as removed only when Harbor no longer has it.
	remaining, err := harborClient.GetScanAllSchedule(ctx)
	if err != nil {
		reason, _ := harbor.MapError(err)
		return r.deleteFailed(ctx, schedule, reason, err.Error())
	}

	if remaining != nil {
		return r.deleteFailed(ctx, schedule, harborv1alpha1.ReasonDeleteBlocked, "Harbor still has the scan-all schedule after the request to remove it")
	}

	_, cron := desiredScanAllSchedule(schedule)
	recordDeleted(r.Recorder, schedule, scanAllScheduleWhat, cron)

	return reconcile.Result{}, r.release(ctx, schedule)
}

// scanAllScheduleDeletionPolicy is the resource's policy, else the connection's default, else Delete.
func scanAllScheduleDeletionPolicy(schedule *harborv1alpha1.HarborScanAllSchedule, connection *harborv1alpha1.HarborConnection) harborv1alpha1.DeletionPolicy {
	if schedule.Spec.DeletionPolicy != "" {
		return schedule.Spec.DeletionPolicy
	}

	if connection != nil && connection.Spec.Defaults.DeletionPolicy != "" {
		return connection.Spec.Defaults.DeletionPolicy
	}

	return harborv1alpha1.DeletionPolicyDelete
}

// deleteFailed keeps the finalizer, records why the deletion cannot finish yet and retries with backoff.
func (r *HarborScanAllScheduleReconciler) deleteFailed(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule, reason, message string) (reconcile.Result, error) {
	if err := r.setReady(ctx, schedule, metav1.ConditionFalse, reason, message); err != nil {
		return reconcile.Result{}, err
	}

	return reconcile.Result{}, fmt.Errorf("removing Harbor's scan-all schedule: %s", reason)
}

// releaseUntouched removes the finalizer without changing Harbor, then records why Harbor's schedule was left in
// place.
func (r *HarborScanAllScheduleReconciler) releaseUntouched(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule, why string) error {
	controllerutil.RemoveFinalizer(schedule, ScanAllScheduleFinalizer)

	// A conflict from a stale copy is returned, so the next attempt reads the resource again before deciding.
	if err := r.Update(ctx, schedule); err != nil {
		return client.IgnoreNotFound(err)
	}

	r.Recorder.Eventf(schedule, nil, corev1.EventTypeNormal, harborv1alpha1.EventReasonOrphaned, "Delete",
		"Left Harbor's scan-all schedule in place: %s", why)

	return nil
}

// release removes the finalizer, leaving Harbor as it is.
func (r *HarborScanAllScheduleReconciler) release(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule) error {
	controllerutil.RemoveFinalizer(schedule, ScanAllScheduleFinalizer)

	return client.IgnoreNotFound(r.Update(ctx, schedule))
}

// harborFailed reports a Harbor error. A spec Harbor rejects waits for a spec change; anything else retries with
// backoff.
func (r *HarborScanAllScheduleReconciler) harborFailed(ctx context.Context, state *scanAllScheduleReconcile, err error) (reconcile.Result, error) {
	reason, retry := harbor.MapError(err)
	r.Wakeups.wakeIfUnavailable(client.ObjectKeyFromObject(state.connection), reason)

	// Harbor answers 412 to every scan-all request when it has no default scanner.
	if reason == harborv1alpha1.ReasonDeleteBlocked {
		reason = harborv1alpha1.ReasonScannerMissing
	}

	if statusErr := r.setReady(ctx, state.schedule, metav1.ConditionFalse, reason, err.Error()); statusErr != nil {
		return reconcile.Result{}, statusErr
	}

	if !retry {
		return reconcile.Result{}, nil
	}

	return reconcile.Result{}, err
}

func (r *HarborScanAllScheduleReconciler) setReferenceResolved(schedule *harborv1alpha1.HarborScanAllSchedule, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&schedule.Status.Conditions, metav1.Condition{
		Type: harborv1alpha1.ConditionReferenceResolved, Status: status, Reason: reason, Message: message, ObservedGeneration: schedule.Generation,
	})
}

// setReady records the Ready condition and emits an event when it changes.
func (r *HarborScanAllScheduleReconciler) setReady(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule, status metav1.ConditionStatus, reason, message string) error {
	previous := meta.FindStatusCondition(schedule.Status.Conditions, harborv1alpha1.ConditionReady)
	changed := previous == nil || previous.Status != status || previous.Reason != reason || previous.Message != message

	schedule.Status.ObservedGeneration = schedule.Generation
	meta.SetStatusCondition(&schedule.Status.Conditions, metav1.Condition{
		Type: harborv1alpha1.ConditionReady, Status: status, Reason: reason, Message: message, ObservedGeneration: schedule.Generation,
	})

	if err := r.updateStatus(ctx, schedule); err != nil {
		return err
	}

	if changed {
		eventType := corev1.EventTypeNormal
		if status != metav1.ConditionTrue {
			eventType = corev1.EventTypeWarning
		}

		r.Recorder.Eventf(schedule, nil, eventType, reason, "Reconcile", "%s", message)
	}

	return nil
}

// updateStatus writes status only when it differs from what the API server has.
func (r *HarborScanAllScheduleReconciler) updateStatus(ctx context.Context, schedule *harborv1alpha1.HarborScanAllSchedule) error {
	stored := &harborv1alpha1.HarborScanAllSchedule{}
	if err := r.Get(ctx, client.ObjectKeyFromObject(schedule), stored); err == nil &&
		stored.ResourceVersion == schedule.ResourceVersion && apiequality.Semantic.DeepEqual(stored.Status, schedule.Status) {
		return nil
	}

	return r.Status().Update(ctx, schedule)
}
