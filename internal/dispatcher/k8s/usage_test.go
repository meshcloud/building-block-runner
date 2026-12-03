//go:build k8s

package k8s

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/meshcloud/building-block-runner/v2/internal/executor"
	"github.com/meshcloud/building-block-runner/v2/internal/metrics"
	"github.com/meshcloud/building-block-runner/v2/internal/usage"
)

type recordedUsage struct {
	record usage.Record
	result string
}

func startUsageDispatcher(t *testing.T, allowedVerbs ...string) (*fake.Clientset, <-chan recordedUsage) {
	t.Helper()
	var allowed atomic.Pointer[[]string]
	allowed.Store(&allowedVerbs)
	return startUsageDispatcherWithAccess(t, &allowed, podAccessRecheck)
}

func startUsageDispatcherWithAccess(t *testing.T, allowedVerbs *atomic.Pointer[[]string], recheck time.Duration) (*fake.Clientset, <-chan recordedUsage) {
	t.Helper()
	clientset := fake.NewClientset()
	clientset.PrependReactor("create", "selfsubjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		review, ok := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		require.True(t, ok)
		attributes := review.Spec.ResourceAttributes
		review.Status.Allowed = attributes.Resource == "pods" && attributes.Namespace == namespace && slices.Contains(*allowedVerbs.Load(), attributes.Verb)
		return true, review, nil
	})
	d, err := newDispatcher(t.Context(), testConfig(nil), clientset)
	require.NoError(t, err)
	d.podAccessRecheck = recheck
	d.fetchOidcIssuer = func(context.Context) (string, error) { return "https://issuer.example.com", nil }
	recorded := make(chan recordedUsage, 10)
	d.recordUsage = func(record usage.Record, result string) { recorded <- recordedUsage{record, result} }
	_, err = d.Init(t.Context())
	require.NoError(t, err)
	return clientset, recorded
}

func terminatedPod(finishedAt time.Time, exitCode int32, message string) *corev1.Pod {
	runUuid := uuid.New().String()
	return &corev1.Pod{
		Name:      "runner-" + runUuid + "-abcde",
		Namespace: namespace,
		UID:       types.UID(uuid.New().String()),
		Labels:    map[string]string{labelRunnerId: runnerUuid, labelRunId: runUuid},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: runnerContainerName,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				ExitCode: exitCode, Message: message, FinishedAt: metav1.NewTime(finishedAt),
			}},
		}}},
	}
}

func receiveUsage(t *testing.T, recorded <-chan recordedUsage) recordedUsage {
	t.Helper()
	select {
	case usage := <-recorded:
		return usage
	case <-time.After(5 * time.Second):
		t.Fatal("no usage recorded")
		return recordedUsage{}
	}
}

func assertNoUsage(t *testing.T, recorded <-chan recordedUsage) {
	t.Helper()
	select {
	case usage := <-recorded:
		t.Fatalf("unexpected usage %+v", usage)
	case <-time.After(100 * time.Millisecond):
	}
}

const noopRecord = `{"mode":"apply","preRunScript":false,"workspace":false,"backend":"meshstack",` +
	`"providers":{"hashicorp/external":"2.3.5"},"state":{"bytes":180,"resources":0}}`

func Test_Usage_RecordsTheTerminationMessageOfEachRunOnce(t *testing.T) {
	clientset, recorded := startUsageDispatcher(t, "list", "watch")
	pods := clientset.CoreV1().Pods(namespace)
	finished := time.Now().Add(time.Second)

	t.Run("records a succeeded run", func(t *testing.T) {
		pod := terminatedPod(finished, executor.ExitStatusDelivered, noopRecord)
		_, err := pods.Create(t.Context(), pod, metav1.CreateOptions{})
		require.NoError(t, err)

		got := receiveUsage(t, recorded)
		assert.Equal(t, usage.Record{
			Mode: "apply", Backend: usage.BackendMeshStack,
			Providers: map[string]string{"hashicorp/external": "2.3.5"},
			State:     &usage.State{Bytes: 180},
		}, got.record)
		assert.Equal(t, metrics.ResultSucceeded, got.result)

		pod.Annotations = map[string]string{"updated": "true"}
		_, err = pods.Update(t.Context(), pod, metav1.UpdateOptions{})
		require.NoError(t, err)
		assertNoUsage(t, recorded)
	})

	t.Run("records a failed run", func(t *testing.T) {
		_, err := pods.Create(t.Context(), terminatedPod(finished, executor.ExitFailedDelivered, noopRecord), metav1.CreateOptions{})
		require.NoError(t, err)

		assert.Equal(t, metrics.ResultFailed, receiveUsage(t, recorded).result)
	})

	t.Run("skips a run without a record, and one that ended before the process started", func(t *testing.T) {
		for _, pod := range []*corev1.Pod{
			terminatedPod(finished, executor.ExitUndelivered, ""),
			terminatedPod(finished, executor.ExitUndelivered, "OOMKilled"),
			terminatedPod(time.Now().Add(-time.Hour), executor.ExitStatusDelivered, noopRecord),
		} {
			_, err := pods.Create(t.Context(), pod, metav1.CreateOptions{})
			require.NoError(t, err)
		}
		assertNoUsage(t, recorded)
	})
}

func Test_Usage_WithoutWatchOnPods_RecordsNothing(t *testing.T) {
	clientset, recorded := startUsageDispatcher(t, "list")

	_, err := clientset.CoreV1().Pods(namespace).Create(t.Context(), terminatedPod(time.Now().Add(time.Second), 0, noopRecord), metav1.CreateOptions{})

	require.NoError(t, err)
	assertNoUsage(t, recorded)
}

func Test_Usage_AccessGrantedLater_RecordsTheRunsFromThen(t *testing.T) {
	var allowed atomic.Pointer[[]string]
	allowed.Store(&[]string{"list"})
	clientset, recorded := startUsageDispatcherWithAccess(t, &allowed, 20*time.Millisecond)
	pods := clientset.CoreV1().Pods(namespace)
	_, err := pods.Create(t.Context(), terminatedPod(time.Now().Add(time.Second), 0, noopRecord), metav1.CreateOptions{})
	require.NoError(t, err)
	assertNoUsage(t, recorded)

	allowed.Store(&[]string{"list", "watch"})

	assert.Equal(t, metrics.ResultSucceeded, receiveUsage(t, recorded).result)
	_, err = pods.Create(t.Context(), terminatedPod(time.Now().Add(time.Second), executor.ExitFailedDelivered, noopRecord), metav1.CreateOptions{})
	require.NoError(t, err)
	assert.Equal(t, metrics.ResultFailed, receiveUsage(t, recorded).result)
}
