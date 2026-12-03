# Building Block Runner

This repository contains the meshStack **Building Block Runners**: processes that pick up infrastructure
provisioning runs, invoke the underlying executor (Terraform, a CI/CD pipeline, or a manual process), and report the result
back. Those runners ship ready-to-use as a core part of [meshStack](https://meshcloud.io), a sovereign internal developer platform where teams
publish self-service infrastructure units called **Building Blocks**.
This public repository lets you deploy and operate runners yourself on your own infrastructure against your meshStack instance.

## Support and contributing

Building Block Runners are part of the commercial meshStack SaaS platform and fall under its SLA.

- **Bugs:** if you are a customer, open a ticket through [support@meshcloud.io](mailto:support@meshcloud.io), and we
  will help you out as quickly as we can.
- **Feature requests:** open one at our [public feedback board](https://feedback.meshcloud.io).
- **Community and open-source questions:** open a [GitHub issue](https://github.com/meshcloud/building-block-runner/issues)
  right here.
- **Pull requests** are welcome. Please reach out through one of the channels above first, especially for a larger
  change, so that your contribution fits the roadmap and nobody does the same work twice.
  [DEVELOPMENT.md](DEVELOPMENT.md) explains how to build, test and release the runner.
- **Security vulnerabilities:** please **do not open a public issue**. See [SECURITY.md](SECURITY.md) for responsible
  disclosure instructions.

For general information about the meshStack platform and Building Blocks, see the [meshStack documentation](https://docs.meshcloud.io).

## Building a runner

This repository builds one Go binary in [`cmd/runner`](cmd/runner/main.go) and containerizes it using Go build tags.
The main [containers](containers/Dockerfile) are `building-block-runner`, which runs every runner type,
and `run-controller` for dispatching runs as Kubernetes jobs.

| Container                   | Go Build tag  | Description                                                                          |
|-----------------------------|---------------|--------------------------------------------------------------------------------------|
| `building-block-runner`     | none          | Runs every runner type as a child process, usually inside a container                |
| `run-controller`            | `k8s`         | Starts each run as a Kubernetes Job using `building-block-runner` as container image |
| `tf-block-runner`           | `tf`          | Executes OpenTofu plans and applies                                                  |
| `github-block-runner`       | `github`      | Triggers GitHub Actions workflows                                                    |
| `gitlab-block-runner`       | `gitlab`      | Triggers GitLab CI pipelines                                                         |
| `azure-devops-block-runner` | `azuredevops` | Triggers Azure DevOps pipelines                                                      |
| `manual-block-runner`       | `manual`      | Represents manual processes (transfers inputs to outputs)                            |

The image `building-block-runner-cache` holds the [cache server](#cache-server), built from
[`cmd/runner-cache`](cmd/runner-cache/main.go) with [`containers/cache/Dockerfile`](containers/cache/Dockerfile).

`task container:build` builds a container from source:

```bash
task container:build TARGET=tf TAGS=tf FOR_TYPES=tf IMAGE=tf-block-runner:dev
```

## Running a runner

Each runner is distributed as a container image and configured via a YAML file. The general steps are:

1. Create a new Building Block Runner in meshStack and create an API key for the runner.
2. Write a `runner-config.yml` as described in [Configuration](#configuration).
3. Deploy the runner container on your infrastructure of choice (Kubernetes, a VM, or locally for testing).
4. Reference the new runner in the Building Block Definition of your choice.

The runner will then poll meshStack for pending runs and execute them.

For deployment guides, see the [meshStack documentation](https://docs.meshcloud.io/guides/platform-ecosystem/how-to-run-building-block-runners/).
We highly recommend creating a new runner via the meshStack UI as it will fully explain and generate the configuration for you.

## Configuration

The runner reads `runner-config.yml` in its working directory, which is `/app` in every image, or the file that
`RUNNER_CONFIG_FILE` names. No image contains one. An environment variable overrides its key of the file.
[`internal/config/testdata/runner-config.yml`](internal/config/testdata/runner-config.yml) is an example with every key.

| Key | Environment variable | Default | Meaning |
|---|---|---|---|
| `uuid` | `RUNNER_UUID` |  | The uuid of the runner in meshStack |
| `meshstack.endpoint` | `MESHSTACK_ENDPOINT` |  | The endpoint URL of the meshStack API |
| `meshstack.apiKey.clientId`, `meshstack.apiKey.clientSecret` | `MESHSTACK_API_KEY`, `MESHSTACK_API_SECRET` |  | The API key of the runner |
| `meshstack.profile` | `MESHSTACK_PROFILE` |  | A stored profile of the meshStack CLI, for a runner on a developer machine |
| `meshstack.workspace` | `MESHSTACK_WORKSPACE` |  | The workspace that owns the runner, needed by `dispatcher.register` |
| `crypto.privateKeys` | `RUNNER_CRYPTO_PRIVATE_KEYS` |  | Private keys as PEM. Inline keys and key files together take exactly one key |
| `crypto.privateKeyFiles` | `RUNNER_CRYPTO_PRIVATE_KEY_FILES` | `runner-private.pem` | Files with a private key each |
| `dispatcher.forTypes` | `RUNNER_DISPATCHER_FOR_TYPES` | set by each image | One of `ALL`, `tf`, `manual`, `github`, `gitlab`, `azureDevOps` |
| `dispatcher.register.displayName` | `RUNNER_DISPATCHER_REGISTER_DISPLAY_NAME` |  | Updates the runner in meshStack with this name, the public key and the type on start |
| `dispatcher.pollingInterval` | `RUNNER_DISPATCHER_POLLING_INTERVAL` | `10s` | Time between two claims |
| `dispatcher.maxConcurrentJobs` | `RUNNER_DISPATCHER_MAX_CONCURRENT_JOBS` | `20` | Runs at the same time, a negative value means unlimited |
| `dispatcher.timeout` | `RUNNER_DISPATCHER_TIMEOUT` | `60m` | Deadline of a run |
| `dispatcher.killGrace` | `RUNNER_DISPATCHER_KILL_GRACE` | `120s` | Time a stopped run gets before it is killed, at least `tf.abortGrace` + 30s |
| `dispatcher.keycloakWif.{url,realm,clientId,clientSecret,tokenLifetime}` | `RUNNER_DISPATCHER_KEYCLOAK_WIF_`<br>`{URL,REALM,CLIENT_ID,CLIENT_SECRET,TOKEN_LIFETIME}` | lifetime `90m` | Issues a Keycloak workload identity token for each tf run |
| `metrics.port` | `RUNNER_METRICS_PORT` | `2112` in every image | Port of `/healthz` and `/metrics` |

The config layouts of the runners before version 2 still work, together with `RUNNER_API_URL`, `RUNNER_API_CLIENT_ID`
and `RUNNER_API_CLIENT_SECRET`, and the runner logs a warning for them on start.

### OpenTofu/Terraform

These keys apply to a runner that executes OpenTofu or Terraform runs: `building-block-runner` and `tf-block-runner`.

| Key | Environment variable | Default | Meaning |
|---|---|---|---|
| `tf.cacheDir` | `RUNNER_TF_CACHE_DIR` | | Has no effect and will be removed |
| `tf.cacheEndpoint` | `RUNNER_TF_CACHE_ENDPOINT` | | URL of a [`runner-cache`](#cache-server), such as `http://runner-cache:8080`. Empty means no cache |
| `tf.initTimeout` | `RUNNER_TF_INIT_TIMEOUT` | `5m` | One deadline for the clone, the install, `tofu init` and the workspace selection |
| `tf.initRetries` | `RUNNER_TF_INIT_RETRIES` | `3` | Retries of a clone after a network failure and of each registry request and provider download |
| `tf.abortGrace` | `RUNNER_TF_ABORT_GRACE` | `60s` | Time tofu gets after an abort to save its state |
| `tf.insecureHostKeys` | `RUNNER_TF_INSECURE_HOST_KEYS` | `false` | Skips the SSH host key check of a git clone |

The `terraformVersion` of a building block definition is an exact version, such as `1.11.0`, or for OpenTofu a version
constraint, such as `~> 1.12`. The runner uses the `tofu` on its `PATH` when it satisfies the version or the
constraint. Otherwise it downloads the exact version, or the newest OpenTofu release that fits the constraint, for the
run. A constraint that allows Terraform 1.5.5 or older is an error, so give Terraform as an exact version.
The tf images ship the OpenTofu of the nixpkgs-unstable revision that
[`containers/nix/flake.lock`](containers/nix/flake.lock) pins.

The tf images also run `aws`, `az`, `bq`, `crane`, `gcloud`, `gh`, `gsutil`, `helm`, `kubectl`, `openssl`, `python`,
`python3` and `stackit` from that nixpkgs revision. Each is a wrapper that holds the store path of its package and fetches
the package from the Nix binary caches, such as cache.nixos.org, on its first call in a pod. That call takes a few
seconds, and later calls start the program at once. Without access to a binary cache, the call fails and names the store
path. [`containers/nix/tools`](containers/nix/tools) lists the wrappers: per line a nixpkgs attribute and its programs.
A package that a run installs with `nix profile add` comes first on the `PATH`.

To clone from an SSH host that [`containers/known_hosts`](containers/known_hosts) does not list, mount your own file
over `/app/known_hosts` of the tf image or point `SSH_KNOWN_HOSTS` to it. `tf.insecureHostKeys` is the last resort.

### Kubernetes Controller

These keys apply to the `run-controller` only.

| Key | Environment variable | Default | Meaning |
|---|---|---|---|
| `k8s.namespace` | `RUNNER_K8S_NAMESPACE` | the namespace of the pod | Namespace of the Jobs of the run-controller |
| `k8s.jobTtl` | `RUNNER_K8S_JOB_TTL` | `60m` | Time a finished Job stays |
| `k8s.jobSpecTemplates.<type>` |  |  | A Job template per runner type. `ALL` merges onto the built-in template and each type onto `ALL` |

The Role of the run-controller needs `get`, `list` and `watch` on `pods` in `k8s.namespace` for the usage metrics of tf
runs. Without `list` and `watch` it warns once and serves none of them, and it checks the access again every 10 minutes,
so a changed Role takes effect without a restart.

### Logs and Health

The runner logs at the level in `RUNNER_LOG_LEVEL`: `debug`, `info` (default), `warn` or `error`, and in the
format in `RUNNER_LOG_FORMAT`: `text` (default) or `json`. Both are environment variables without a key in the file.
A run process gets both, and `GOCOVERDIR` for a binary built with `-cover`. Each line of a step log, which holds the
tofu output of the customer, is logged at `debug` only.

The runner serves `/healthz` for liveness probes and `/metrics` on the port in `metrics.port` or `RUNNER_METRICS_PORT`,
or in `PORT` when neither is set, and serves neither endpoint without a port. Every image sets `RUNNER_METRICS_PORT=2112`.

The run-controller also counts what its tf runs use. Each run writes a usage record to the termination message of its
container, and the run-controller reads it from the pod:

| Metric | Labels | Meaning |
|---|---|---|
| `building_block_runner_tf_runs_total` | `mode`, `result`, `pre_run_script`, `workspace`, `backend` | Finished tf runs. `backend` is `meshstack`, `none` or the type of the backend block |
| `building_block_runner_tf_provider_runs_total` | `provider`, `version` | Finished tf runs per provider in their lock file. Beyond 200 pairs, both labels are `other` |
| `building_block_runner_tf_tool_runs_total` | `tool`, `source` | Finished tf runs per Nix package they used. `source` is `wrapper` for a CLI of the image that the run called, and `profile` for a package that the run added with `nix profile add`. Beyond 100 pairs, both labels are `other` |
| `building_block_runner_tf_state_size_bytes` | `main_provider` | State size after an apply or a plan |
| `building_block_runner_tf_state_resources` | `main_provider` | Managed resource instances in the state after an apply or a plan |

`main_provider` is the provider with the most managed resource instances, leaving out the built-in `terraform` provider
of `terraform_data`. It is `none` for a state without such instances, and `other` beyond 50 providers. A provider of the OpenTofu or Terraform registry drops its host, as in `hashicorp/aws`.

## Cache server

`runner-cache` serves the tf runs of a runner from a directory on disk. It caches:

- the providers of `registry.opentofu.org` and `registry.terraform.io` through the provider registry protocol: the
  version lists, the download descriptions, the `SHA256SUMS` files with their signatures, and the zips. Modules are not
  cached;
- the Nix binary cache of cache.nixos.org: narinfo and NAR files. The wrappers of the tf images and `nix profile add`
  in a pre-run script fetch through it.

A zip is stored only when its sha256 matches the `shasum` of its download description, and tofu checks the signature of
the `SHA256SUMS` itself. Nix checks the signature of a narinfo against the key of cache.nixos.org. A version list is
served for `-list-ttl` without asking the registry, and its stored copy is served when the registry fails. When a
registry fails and nothing is stored, the cache asks the other registry, which mirrors it. A zip whose first byte takes
more than 2 seconds is requested from the other registry as well, and the first to answer wins. A narinfo that
cache.nixos.org lacks is asked for again on the next request. Concurrent requests for an object share one download.

| Flag | Default | Meaning |
|---|---|---|
| `-dir` | | Directory of the stored objects (required) |
| `-listen` | `:8080` | Address to serve on |
| `-max-size` | `80%` | Size limit of the stored objects, as a percentage of the volume of `-dir` or as a byte size, such as `20Gi`. The least recently used objects make room for a new one; an object larger than the limit is served but not stored |
| `-max-age` | `168h` | An object that no request used for this long is removed, checked hourly |
| `-list-ttl` | `1h` | Time a provider version list is served without asking its registry |

The server reads no environment variables of its own; `HTTPS_PROXY` and `NO_PROXY` apply to its upstream requests, and
`SSL_CERT_DIR` adds a directory of CA certificates to those of the image. Its image stores the objects in `/cache`, runs
as uid 2000 and listens on 8080. It serves `GET /healthz` and `GET /metrics`:

| Metric | Labels | Meaning |
|---|---|---|
| `building_block_runner_cache_requests_total` | `kind`, `result` | Requests by `kind` (`provider-versions`, `provider-download`, `provider-zip`, `nix`) and `result` (`hit`, `miss`, `stale`, `error`) |
| `building_block_runner_cache_serve_duration_seconds` | `kind`, `result` | Time until the response was written |
| `building_block_runner_cache_stored_bytes` | | Size of the stored objects |
| `building_block_runner_cache_evictions_total` | | Objects removed for room or for their age |

A runner with `tf.cacheEndpoint` checks `GET /healthz` at the start of each tf run and runs without the cache, with a
warning in the run log, when the cache does not answer within 3 seconds. Otherwise tofu takes its providers through the
cache, which the runner configures in a CLI config file per run on top of the file in `TF_CLI_CONFIG_FILE`, and Nix
gets the cache as `extra-substituters` in `NIX_CONFIG`. For the `run-controller`, set `tf.cacheEndpoint` on the
controller; its Jobs get the setting with the rest of the tf config.

Hits are sent from the files with `sendfile`, so the server relies on the page cache of its pod: give it a memory limit
well above the objects that runs use often, such as a request of `1Gi` and a limit of `4Gi`.

Run it as a Deployment with one replica, the strategy `Recreate`, a `ReadWriteOnce` PersistentVolumeClaim and a Service:

```yaml
spec:
  replicas: 1
  strategy:
    type: Recreate
  template:
    spec:
      securityContext:
        fsGroup: 2000 # the images run as uid 2000
      containers:
        - name: runner-cache
          image: ghcr.io/meshcloud/run-controller:<version>
          command: ["/app/entrypoint.sh", "/app/runner-cache", "-dir", "/cache"]
          ports:
            - containerPort: 8080
          readinessProbe:
            httpGet: { path: /healthz, port: 8080 }
          resources:
            requests: { memory: 1Gi }
            limits: { memory: 4Gi }
          volumeMounts:
            - { name: cache, mountPath: /cache }
      volumes:
        - name: cache
          persistentVolumeClaim:
            claimName: runner-cache
```

On Kubernetes 1.29 or later it can also run in each Job as a native sidecar, an init container with
`restartPolicy: Always`, with `tf.cacheEndpoint: http://localhost:8080`. Such a cache lives as long as its pod, unless
its `-dir` is a volume that the Jobs share.

## Development

[DEVELOPMENT.md](DEVELOPMENT.md) describes the repository structure, how to build, test and run the runner locally, and
how to release it.
