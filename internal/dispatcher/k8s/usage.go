//go:build k8s

package k8s

import (
	"context"
	"log/slog"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/metrics"
	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

// podAccessRecheck is how often a run-controller without access to pods checks again, as a changed Role does not
// restart it.
const podAccessRecheck = 10 * time.Minute

// watchUsage needs to watch pods, which a Role of an older runner version does not grant. Without the check, the
// informer would log the denial over and over.
func (d *Dispatcher) watchUsage(ctx context.Context) error {
	missing := d.missingPodAccess(ctx)
	if missing == "" {
		return d.addUsageHandler(ctx)
	}
	slog.WarnContext(ctx, "serving no usage metrics of tf runs until the run-controller may "+missing+" pods", "dispatcher", "k8s", "namespace", d.cfg.K8s.Namespace)
	go d.watchUsageOnceAllowed(ctx)
	return nil
}

func (d *Dispatcher) watchUsageOnceAllowed(ctx context.Context) {
	ticker := time.NewTicker(d.podAccessRecheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if d.missingPodAccess(ctx) != "" {
			continue
		}
		if err := d.addUsageHandler(ctx); err != nil {
			slog.WarnContext(ctx, "watching the pods for usage metrics failed", "dispatcher", "k8s", "error", err)
			return
		}
		d.factory.Start(d.stopped)
		slog.InfoContext(ctx, "serving the usage metrics of tf runs, as the run-controller may now watch pods", "dispatcher", "k8s")
		return
	}
}

func (d *Dispatcher) addUsageHandler(ctx context.Context) error {
	observed := map[types.UID]bool{}
	_, err := d.factory.Core().V1().Pods().Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { d.observeUsage(ctx, obj, observed) },
		UpdateFunc: func(_, obj any) { d.observeUsage(ctx, obj, observed) },
		DeleteFunc: func(obj any) {
			if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj = tombstone.Obj
			}
			if pod, ok := obj.(*corev1.Pod); ok {
				delete(observed, pod.UID)
			}
		},
	})
	return err
}

func (d *Dispatcher) missingPodAccess(ctx context.Context) (verb string) {
	for _, verb := range []string{"list", "watch"} {
		review, err := d.clientset.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: d.cfg.K8s.Namespace, Verb: verb, Resource: "pods",
			}},
		}, metav1.CreateOptions{})
		if err != nil {
			slog.WarnContext(ctx, "checking the access to pods failed", "dispatcher", "k8s", "error", err)
			return verb
		}
		if !review.Status.Allowed {
			return verb
		}
	}
	return ""
}

// observeUsage counts a pod once, and only when it ended after this process started, as the earlier process counted
// the pods that ended before.
func (d *Dispatcher) observeUsage(ctx context.Context, obj any, observed map[types.UID]bool) {
	pod, ok := obj.(*corev1.Pod)
	if !ok || observed[pod.UID] {
		return
	}
	terminated := runnerTerminated(pod)
	if terminated == nil || terminated.FinishedAt.Time.Before(d.started) {
		return
	}
	observed[pod.UID] = true
	if terminated.Message == "" {
		return
	}
	record, err := usage.Parse(terminated.Message)
	if err != nil {
		slog.WarnContext(ctx, "the termination message of the run is no usage record", "dispatcher", "k8s", "pod", pod.Name, "error", err)
		return
	}
	result := metrics.ResultFailed
	if terminated.ExitCode == executor.ExitStatusDelivered {
		result = metrics.ResultSucceeded
	}
	d.recordUsage(record, result)
}

func runnerTerminated(pod *corev1.Pod) *corev1.ContainerStateTerminated {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == runnerContainerName {
			return status.State.Terminated
		}
	}
	return nil
}
