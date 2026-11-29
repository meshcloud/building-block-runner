//go:build k8s

package k8s

import (
	"context"
	"encoding/json/v2"
	"log/slog"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"

	"github.com/meshcloud/building-block-runner/v2/internal/metrics"
	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

func (d *Dispatcher) watchUsage(ctx context.Context) error {
	informer := d.factory.Core().V1().Pods().Informer()
	if err := informer.SetWatchErrorHandler(func(_ *cache.Reflector, err error) {
		slog.WarnContext(ctx, "watching the pods for the usage metrics of tf runs failed", "dispatcher", "k8s", "namespace", d.cfg.K8s.Namespace, "error", err)
	}); err != nil {
		return err
	}
	observed := map[types.UID]bool{}
	_, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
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

// An earlier process counted the pods that ended before this one started.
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
	var record usage.Record
	if err := json.Unmarshal([]byte(terminated.Message), &record); err != nil {
		slog.WarnContext(ctx, "the termination message of the run is no usage record", "dispatcher", "k8s", "pod", pod.Name, "error", err)
		return
	}
	metrics.ObserveUsage(record)
}

func runnerTerminated(pod *corev1.Pod) *corev1.ContainerStateTerminated {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == runnerContainerName {
			return status.State.Terminated
		}
	}
	return nil
}
