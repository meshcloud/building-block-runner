//go:build k8s

package k8s

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/meshcloud/meshstack-cli/client"
	"github.com/meshcloud/meshstack-cli/client/types/xurl"
	"github.com/meshcloud/meshstack-cli/pkg/setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/meshcloud/building-block-runner/v2/internal/build"
	"github.com/meshcloud/building-block-runner/v2/internal/config"
	"github.com/meshcloud/building-block-runner/v2/internal/config/xtime"
	"github.com/meshcloud/building-block-runner/v2/internal/dispatcher"
	"github.com/meshcloud/building-block-runner/v2/internal/executor"
)

const namespace = "runners"

var runnerUuid = "98520496-627d-43e6-82da-ce499179ff3f"

func testConfig(templates config.JobSpecTemplates) config.Config {
	var cfg config.Config
	cfg.Uuid = uuid.MustParse(runnerUuid)
	cfg.Meshstack.Endpoint = xurl.MustParsef("https://meshstack.example.com")
	cfg.Dispatcher.ForTypes = config.RunnerTypes{config.RunnerTypeAll}
	cfg.Dispatcher.Timeout = xtime.Minutes(45)
	cfg.Dispatcher.KillGrace = xtime.Seconds(150)
	cfg.K8s = &config.K8s{Namespace: namespace, JobTtl: new(xtime.Minutes(60)), JobSpecTemplates: templates}
	return cfg
}

func runnerTemplate(container corev1.Container, podSpec corev1.PodSpec) config.JobSpecTemplate {
	container.Name = runnerContainerName
	podSpec.Containers = append(podSpec.Containers, container)
	return config.JobSpecTemplate{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: podSpec}}}
}

func newTfRun() dispatcher.Run {
	run := dispatcher.Run{Metadata: client.MeshBuildingBlockRunMetadata{Uuid: uuid.New().String()}}
	run.Spec.RunToken = "a-run-token"
	run.Spec.Definition.Uuid = "f3228cf4-acde-4ff3-a0a5-1720b69d5bcd"
	run.Spec.Definition.Spec.WorkspaceIdentifier = "my-workspace"
	run.Spec.Definition.Spec.Implementation = client.MeshBuildingBlockRunImplementation{Type: client.MeshBuildingBlockRunImplementationTypeTerraform, Terraform: &client.MeshBuildingBlockRunTerraformImplementation{}}
	return run
}

// newTestDispatcher leaves Init to the caller: PrependReactor takes no lock, so reactors must be added before Init starts the informers.
func newTestDispatcher(t *testing.T, ctx context.Context, cfg config.Config, jobs ...*batchv1.Job) (*Dispatcher, *fake.Clientset) {
	t.Helper()
	clientset := fake.NewClientset()
	for _, job := range jobs {
		_, err := clientset.BatchV1().Jobs(namespace).Create(ctx, job, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	d, err := newDispatcher(ctx, cfg, clientset)
	require.NoError(t, err)
	d.fetchOidcIssuer = func(context.Context) (string, error) { return "https://issuer.example.com", nil }
	return d, clientset
}

func startTestDispatcher(t *testing.T, ctx context.Context, cfg config.Config, jobs ...*batchv1.Job) (*Dispatcher, *fake.Clientset, dispatcher.InitState) {
	t.Helper()
	d, clientset := newTestDispatcher(t, ctx, cfg, jobs...)
	state, err := d.Init(ctx)
	require.NoError(t, err)
	return d, clientset, state
}

func Test_Dispatch_CreatesAJobWithItsRunInASecret(t *testing.T) {
	template := runnerTemplate(corev1.Container{
		Image:           "ghcr.io/meshcloud/tf-block-runner:main",
		Env:             []corev1.EnvVar{{Name: "TF_LOG", Value: "DEBUG"}, {Name: executor.EnvRunJson, Value: "/elsewhere"}},
		SecurityContext: &corev1.SecurityContext{Privileged: new(true)},
		Resources:       corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}},
	}, corev1.PodSpec{
		RestartPolicy:                 corev1.RestartPolicyOnFailure,
		TerminationGracePeriodSeconds: new(int64(5)),
		ServiceAccountName:            "privileged",
		Volumes:                       []corev1.Volume{{Name: runVolumeName}, {Name: "trusted-certs"}},
	})
	template.Labels = map[string]string{labelRunnerId: "another-runner", "team": "platform"}
	template.Spec.BackoffLimit = new(int32(3))
	cfg := testConfig(config.JobSpecTemplates{config.RunnerTypeTf: template})
	d, clientset, _ := startTestDispatcher(t, t.Context(), cfg)
	run := newTfRun()
	getSecret := func(clientset *fake.Clientset, run dispatcher.Run) *corev1.Secret {
		secret, err := clientset.CoreV1().Secrets(namespace).Get(t.Context(), "run-json-"+run.Metadata.Uuid, metav1.GetOptions{})
		require.NoError(t, err)
		return secret
	}

	t.Run("merges the job skeleton over the template", func(t *testing.T) {
		require.NoError(t, d.Dispatch(t.Context(), run, ""))

		job, err := clientset.BatchV1().Jobs(namespace).Get(t.Context(), "runner-"+run.Metadata.Uuid, metav1.GetOptions{})
		require.NoError(t, err)
		assert.Equal(t, runnerUuid, job.Labels[labelRunnerId])
		assert.Equal(t, "platform", job.Labels["team"])
		assert.Equal(t, "TERRAFORM", job.Labels[labelRunnerType])
		assert.Equal(t, int64(45*60), *job.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, int32(0), *job.Spec.BackoffLimit)
		assert.Equal(t, []batchv1.PodFailurePolicyRule{{
			Action: batchv1.PodFailurePolicyActionFailJob,
			OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
				ContainerName: new(runnerContainerName),
				Operator:      batchv1.PodFailurePolicyOnExitCodesOpIn,
				Values:        []int32{executor.ExitFailedDelivered},
			},
		}}, job.Spec.PodFailurePolicy.Rules)
		assert.Equal(t, int32(60*60), *job.Spec.TTLSecondsAfterFinished)

		pod := job.Spec.Template.Spec
		assert.Equal(t, corev1.RestartPolicyNever, pod.RestartPolicy)
		assert.Equal(t, int64(150), *pod.TerminationGracePeriodSeconds)
		assert.Equal(t, "workspace.my-workspace.buildingblockdefinition.f3228cf4-acde-4ff3-a0a5-1720b69d5bcd", pod.ServiceAccountName)
		assert.Equal(t, []string{"trusted-certs", runVolumeName, workVolumeName, "service-account-token-azure", "service-account-token-gcp", "service-account-token-aws"}, names(pod.Volumes, volumeName))
		assert.Equal(t, "run-json-"+run.Metadata.Uuid, pod.Volumes[1].Secret.SecretName)
		assert.Equal(t, &corev1.EmptyDirVolumeSource{}, pod.Volumes[2].EmptyDir)

		container := pod.Containers[0]
		assert.Equal(t, "ghcr.io/meshcloud/tf-block-runner:main", container.Image)
		assert.Equal(t, restrictedSecurityContext(), container.SecurityContext)
		assert.Equal(t, workDir, container.WorkingDir)
		assert.Equal(t, []string{workVolumeName}, names(slices.DeleteFunc(slices.Clone(container.VolumeMounts), func(mount corev1.VolumeMount) bool {
			return mount.MountPath != workDir
		}), volumeMountName))
		env := map[string]corev1.EnvVar{}
		for _, envVar := range container.Env {
			env[envVar.Name] = envVar
		}
		assert.Equal(t, "DEBUG", env["TF_LOG"].Value)
		assert.Equal(t, "/var/run/secrets/meshstack/run.json", env[executor.EnvRunJson].Value)
		assert.JSONEq(t, `{"cacheEndpoint":"","insecureHostKeys":false,"initTimeout":"0s","initRetries":0,"abortGrace":"0s"}`, env[executor.EnvConfig].Value)
		assert.Equal(t, "https://meshstack.example.com", env[setting.Endpoint.EnvKey()].Value)
		assert.Equal(t, corev1.EnvVar{
			Name:      setting.ApiToken.EnvKey(),
			ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{Name: "run-json-" + run.Metadata.Uuid, Key: runTokenKey}},
		}, env[setting.ApiToken.EnvKey()])
		assert.Equal(t, resource.MustParse("2Gi"), container.Resources.Limits[corev1.ResourceMemory])
		assert.Equal(t, resource.MustParse("256Mi"), container.Resources.Requests[corev1.ResourceMemory])
	})

	t.Run("stores the run in the Secret of the Job", func(t *testing.T) {
		secret := getSecret(clientset, run)
		assert.Equal(t, "Job", secret.OwnerReferences[0].Kind)
		assert.ElementsMatch(t, []string{runFile, runTokenKey}, slices.Collect(maps.Keys(secret.Data)))
		assert.Contains(t, string(secret.Data[runFile]), `"runToken":"a-run-token"`)
		assert.Equal(t, "a-run-token", string(secret.Data[runTokenKey]))
	})

	t.Run("mounts the Keycloak token from the Secret next to the service account tokens", func(t *testing.T) {
		withToken := newTfRun()

		require.NoError(t, d.Dispatch(t.Context(), withToken, "a-wif-token"))

		assert.Equal(t, "a-wif-token", string(getSecret(clientset, withToken).Data[wifTokenKey]))
		job, err := clientset.BatchV1().Jobs(namespace).Get(t.Context(), "runner-"+withToken.Metadata.Uuid, metav1.GetOptions{})
		require.NoError(t, err)
		pod := job.Spec.Template.Spec
		assert.Equal(t, []string{"trusted-certs", runVolumeName, workVolumeName, keycloakWifVolumeName, "service-account-token-azure", "service-account-token-gcp", "service-account-token-aws"}, names(pod.Volumes, volumeName))
		assert.Equal(t, &corev1.SecretVolumeSource{
			SecretName: "run-json-" + withToken.Metadata.Uuid,
			Items:      []corev1.KeyToPath{{Key: wifTokenKey, Path: "token"}},
		}, pod.Volumes[3].Secret)
		container := pod.Containers[0]
		assert.Contains(t, container.VolumeMounts, corev1.VolumeMount{Name: keycloakWifVolumeName, MountPath: "/var/run/secrets/workload-identity/meshstack", ReadOnly: true})
		assert.Contains(t, container.Env, corev1.EnvVar{Name: dispatcher.EnvKeycloakWifToken, Value: "/var/run/secrets/workload-identity/meshstack/token"})
	})

	t.Run("fails for a run too large for a Secret", func(t *testing.T) {
		large := newTfRun()
		large.Spec.BuildingBlock.Spec.Inputs = []client.MeshBuildingBlockRunInput{{Key: "large", Value: strings.Repeat("x", 1<<20)}}

		assert.ErrorIs(t, d.Dispatch(t.Context(), large, ""), dispatcher.ErrRunTooLarge)
	})

	t.Run("retries a transient create error and takes AlreadyExists for success", func(t *testing.T) {
		var secretCreates, jobCreates int
		d, clientset := newTestDispatcher(t, t.Context(), cfg)
		clientset.PrependReactor("create", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
			secretCreates++
			return secretCreates == 1, nil, apierrors.NewTooManyRequests("slow down", 0)
		})
		clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
			jobCreates++
			if jobCreates > 1 {
				return false, nil, nil
			}
			create, ok := action.(k8stesting.CreateAction)
			require.True(t, ok)
			require.NoError(t, clientset.Tracker().Create(create.GetResource(), create.GetObject(), create.GetNamespace()))
			return true, nil, apierrors.NewServiceUnavailable("timed out after the create")
		})
		_, err := d.Init(t.Context())
		require.NoError(t, err)
		retried := newTfRun()

		require.NoError(t, d.Dispatch(t.Context(), retried, ""))

		assert.Equal(t, 2, secretCreates)
		assert.Equal(t, 2, jobCreates)
		assert.Equal(t, "runner-"+retried.Metadata.Uuid, getSecret(clientset, retried).OwnerReferences[0].Name)
	})

	t.Run("fails at once on a permanent create error", func(t *testing.T) {
		var jobCreates int
		d, clientset := newTestDispatcher(t, t.Context(), cfg)
		clientset.PrependReactor("create", "jobs", func(k8stesting.Action) (bool, runtime.Object, error) {
			jobCreates++
			return true, nil, apierrors.NewForbidden(batchv1.Resource("jobs"), "runner", errors.New("quota exceeded"))
		})
		_, err := d.Init(t.Context())
		require.NoError(t, err)

		require.ErrorContains(t, d.Dispatch(t.Context(), newTfRun(), ""), "quota exceeded")
		assert.Equal(t, 1, jobCreates)
	})
}

func Test_Dispatch_TagsATaglessImageWithTheRunnerVersion(t *testing.T) {
	version := build.Version
	t.Cleanup(func() { build.Version = version })
	build.Version = "v1.2.3"
	template := runnerTemplate(corev1.Container{Image: "ghcr.io/meshcloud/tf-block-runner"}, corev1.PodSpec{})
	d, clientset, _ := startTestDispatcher(t, t.Context(), testConfig(config.JobSpecTemplates{config.RunnerTypeAll: template}))
	run := newTfRun()

	require.NoError(t, d.Dispatch(t.Context(), run, ""))

	job, err := clientset.BatchV1().Jobs(namespace).Get(t.Context(), "runner-"+run.Metadata.Uuid, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "ghcr.io/meshcloud/tf-block-runner:v1.2.3", job.Spec.Template.Spec.Containers[0].Image)
}

func Test_Dispatch_TakesTheJobTtlFromTheConfigUnlessTheTemplateSetsIt(t *testing.T) {
	cfg := testConfig(config.JobSpecTemplates{
		config.RunnerTypeAll:    runnerTemplate(corev1.Container{Image: "ghcr.io/meshcloud/building-block-runner"}, corev1.PodSpec{}),
		config.RunnerTypeManual: {Spec: batchv1.JobSpec{TTLSecondsAfterFinished: new(int32(30))}},
	})
	cfg.K8s.JobTtl = &xtime.Duration[xtime.Minute]{Duration: 90 * time.Second}
	d, clientset, _ := startTestDispatcher(t, t.Context(), cfg)
	ttlOf := func(run dispatcher.Run) int32 {
		t.Helper()
		require.NoError(t, d.Dispatch(t.Context(), run, ""))
		job, err := clientset.BatchV1().Jobs(namespace).Get(t.Context(), "runner-"+run.Metadata.Uuid, metav1.GetOptions{})
		require.NoError(t, err)
		return *job.Spec.TTLSecondsAfterFinished
	}

	assert.Equal(t, int32(90), ttlOf(newTfRun()))
	manual := newTfRun()
	manual.Spec.Definition.Spec.Implementation = client.MeshBuildingBlockRunImplementation{Type: client.MeshBuildingBlockRunImplementationTypeManual}
	assert.Equal(t, int32(30), ttlOf(manual))
}

func Test_Dispatch_MakesEveryJobOfADefinitionAnOwnerOfItsServiceAccount(t *testing.T) {
	d, clientset := newTestDispatcher(t, t.Context(), testConfig(config.JobSpecTemplates{config.RunnerTypeAll: runnerTemplate(corev1.Container{Image: "ghcr.io/meshcloud/tf-block-runner:main"}, corev1.PodSpec{})}))
	// The fake clientset sets no uid, the merge key of owner references.
	clientset.PrependReactor("create", "jobs", func(action k8stesting.Action) (bool, runtime.Object, error) {
		job, ok := action.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		require.True(t, ok)
		job.UID = types.UID(job.Name)
		return false, nil, nil
	})
	_, err := d.Init(t.Context())
	require.NoError(t, err)
	first, second := newTfRun(), newTfRun()

	require.NoError(t, d.Dispatch(t.Context(), first, ""))
	require.NoError(t, d.Dispatch(t.Context(), second, ""))

	serviceAccount, err := clientset.CoreV1().ServiceAccounts(namespace).Get(t.Context(), "workspace.my-workspace.buildingblockdefinition.f3228cf4-acde-4ff3-a0a5-1720b69d5bcd", metav1.GetOptions{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"runner-" + first.Metadata.Uuid, "runner-" + second.Metadata.Uuid}, names(serviceAccount.OwnerReferences, func(owner metav1.OwnerReference) string { return owner.Name }))
	for _, owner := range serviceAccount.OwnerReferences {
		assert.Equal(t, "Job", owner.Kind)
		assert.Nil(t, owner.Controller, "a Job is no controller of the shared account")
	}
}

func Test_Dispatch_RefusesARunTypeOutsideForTypes(t *testing.T) {
	cfg := testConfig(config.JobSpecTemplates{config.RunnerTypeAll: runnerTemplate(corev1.Container{Image: "runner"}, corev1.PodSpec{})})
	cfg.Dispatcher.ForTypes = config.RunnerTypes{config.RunnerTypeManual}
	d, clientset, _ := startTestDispatcher(t, t.Context(), cfg)

	err := d.Dispatch(t.Context(), newTfRun(), "")

	require.EqualError(t, err, "this runner does not run tf runs")
	jobs, err := clientset.BatchV1().Jobs(namespace).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, jobs.Items)
}

func names[T any](items []T, name func(T) string) []string {
	var result []string
	for _, item := range items {
		result = append(result, name(item))
	}
	return result
}

func runningJob(runUuid string) *batchv1.Job {
	return &batchv1.Job{
		Name:      "runner-" + runUuid,
		Namespace: namespace,
		Labels:    map[string]string{labelRunnerId: runnerUuid, labelRunId: runUuid},
	}
}

func withCondition(job *batchv1.Job, conditionType batchv1.JobConditionType, reason string) *batchv1.Job {
	job = job.DeepCopy()
	job.Status.Conditions = append(job.Status.Conditions, batchv1.JobCondition{Type: conditionType, Status: corev1.ConditionTrue, Reason: reason, Message: "details"})
	return job
}

func receive(t *testing.T, d *Dispatcher) dispatcher.Finished {
	t.Helper()
	select {
	case finished := <-d.Finished():
		return finished
	case <-time.After(5 * time.Second):
		t.Fatal("no run finished")
		return dispatcher.Finished{}
	}
}

func assertNoneFinished(t *testing.T, d *Dispatcher) {
	t.Helper()
	select {
	case finished := <-d.Finished():
		t.Fatalf("unexpected finished run %+v", finished)
	case <-time.After(100 * time.Millisecond):
	}
}

func Test_InitAndFinished_ReportTheJobsOfThisRunner(t *testing.T) {
	running, ending, reportedByRun, failed, reported, succeeded := uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String(), uuid.New().String()
	reportedJob := withCondition(runningJob(reported), batchv1.JobFailed, "BackoffLimitExceeded")
	reportedJob.Annotations = map[string]string{annotationFailureReported: "true"}
	ctx, cancel := context.WithCancel(t.Context())
	d, clientset, state := startTestDispatcher(t, ctx, testConfig(nil),
		runningJob(running),
		runningJob(ending),
		runningJob(reportedByRun),
		withCondition(runningJob(failed), batchv1.JobFailed, "DeadlineExceeded"),
		reportedJob,
		withCondition(runningJob(succeeded), batchv1.JobComplete, ""),
	)
	jobs := clientset.BatchV1().Jobs(namespace)

	t.Run("Init returns the running Jobs and the workload identity", func(t *testing.T) {
		assert.ElementsMatch(t, []string{running, ending, reportedByRun}, state.Running)
		assert.Equal(t, "https://issuer.example.com", *state.WorkloadIdentity.Issuer)
	})

	failure := receive(t, d)

	t.Run("reports the failed Jobs of a previous process", func(t *testing.T) {
		assert.Equal(t, failed, failure.RunUuid)
		assert.Equal(t, executor.ExitUndelivered, failure.ExitCode)
		assert.Equal(t, "The Kubernetes Job runner-"+failed+" failed: DeadlineExceeded: details", failure.Failure)
		assertNoneFinished(t, d)
	})

	t.Run("annotates a failed Job only once the report is confirmed", func(t *testing.T) {
		annotations := func() map[string]string {
			job, err := jobs.Get(t.Context(), "runner-"+failed, metav1.GetOptions{})
			require.NoError(t, err)
			return job.Annotations
		}
		assert.Empty(t, annotations())

		failure.Reported(t.Context())

		assert.Equal(t, map[string]string{annotationFailureReported: "true"}, annotations())
	})

	t.Run("reports a Job that finishes with the exit code of its conditions", func(t *testing.T) {
		_, err := jobs.UpdateStatus(t.Context(), withCondition(runningJob(running), batchv1.JobComplete, ""), metav1.UpdateOptions{})
		require.NoError(t, err)
		finished := receive(t, d)
		assert.Equal(t, running, finished.RunUuid)
		assert.Equal(t, executor.ExitStatusDelivered, finished.ExitCode)

		_, err = jobs.UpdateStatus(t.Context(), withCondition(runningJob(reportedByRun), batchv1.JobFailed, batchv1.JobReasonPodFailurePolicy), metav1.UpdateOptions{})
		require.NoError(t, err)
		finished = receive(t, d)
		assert.Equal(t, reportedByRun, finished.RunUuid)
		assert.Equal(t, executor.ExitFailedDelivered, finished.ExitCode)
		assert.Nil(t, finished.Reported)

		_, err = jobs.UpdateStatus(t.Context(), withCondition(runningJob(ending), batchv1.JobFailed, "BackoffLimitExceeded"), metav1.UpdateOptions{})
		require.NoError(t, err)
		failure := receive(t, d)
		assert.Equal(t, ending, failure.RunUuid)
		assert.Equal(t, executor.ExitUndelivered, failure.ExitCode)
		assert.Contains(t, failure.Failure, "BackoffLimitExceeded")
		assertNoneFinished(t, d)
	})

	t.Run("closes when the context ends", func(t *testing.T) {
		cancel()

		_, open := <-d.Finished()
		assert.False(t, open)
	})
}

func Test_JobDeletedWhileRunning_FinishesUndelivered(t *testing.T) {
	running := uuid.New().String()
	d, clientset, state := startTestDispatcher(t, t.Context(), testConfig(nil), runningJob(running))
	assert.Equal(t, []string{running}, state.Running)

	require.NoError(t, clientset.BatchV1().Jobs(namespace).Delete(t.Context(), "runner-"+running, metav1.DeleteOptions{}))

	finished := receive(t, d)
	assert.Equal(t, running, finished.RunUuid)
	assert.Equal(t, executor.ExitUndelivered, finished.ExitCode)
	assert.Equal(t, "The Kubernetes Job runner-"+running+" was deleted before it finished.", finished.Failure)
	assertNoneFinished(t, d)
}

func Test_ExitCodeOf_MapsTheJobConditions(t *testing.T) {
	reported := withCondition(runningJob(uuid.New().String()), batchv1.JobFailed, "BackoffLimitExceeded")
	reported.Annotations = map[string]string{annotationFailureReported: "true"}
	for name, test := range map[string]struct {
		job      *batchv1.Job
		exitCode int
		finished bool
	}{
		"running":                      {job: runningJob(uuid.New().String())},
		"complete":                     {job: withCondition(runningJob(uuid.New().String()), batchv1.JobComplete, ""), exitCode: executor.ExitStatusDelivered, finished: true},
		"failed by the failure policy": {job: withCondition(runningJob(uuid.New().String()), batchv1.JobFailed, batchv1.JobReasonPodFailurePolicy), exitCode: executor.ExitFailedDelivered, finished: true},
		"failed and reported":          {job: reported, exitCode: executor.ExitFailedDelivered, finished: true},
		"failed otherwise":             {job: withCondition(runningJob(uuid.New().String()), batchv1.JobFailed, "DeadlineExceeded"), exitCode: executor.ExitUndelivered, finished: true},
	} {
		t.Run(name, func(t *testing.T) {
			exitCode, finished := exitCodeOf(test.job)

			assert.Equal(t, test.exitCode, exitCode)
			assert.Equal(t, test.finished, finished)
		})
	}
}

func Test_WorkloadIdentity_MatchesTheServiceAccountAndTokenMounts(t *testing.T) {
	wif := newWorkloadIdentity(namespace, "https://issuer.example.com")

	assert.Equal(t, "system:serviceaccount:runners:workspace.{{ workspaceIdentifier }}.buildingblockdefinition.{{ buildingBlockDefinitionUuid }}", *wif.SubjectTemplate)
	assert.Equal(t, &client.MeshRunnerWifProviderConfig{Audience: "gcp-workload-identity-provider:runners", TokenPath: "/var/run/secrets/workload-identity/gcp/token"}, wif.Gcp)
}
