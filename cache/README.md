# runner-cache

`runner-cache` is a caching HTTP proxy for the OpenTofu/Terraform providers and the Nix packages that building block
runs download. With it, a run takes these files from the local network instead of the public registries, which makes
runs faster and keeps them working when an upstream is slow or down.

It is nginx with the njs module and a single config file. Each runner release publishes the image
[`ghcr.io/meshcloud/building-block-runner-cache`](https://github.com/meshcloud/building-block-runner/pkgs/container/building-block-runner-cache)
and [`docker.io/meshcloud/building-block-runner-cache`](https://hub.docker.com/r/meshcloud/building-block-runner-cache),
tagged with the release version and `latest`.

## How a runner uses it

Only the `tf` runner uses the cache. Set `tf.cacheEndpoint` (env `RUNNER_TF_CACHE_ENDPOINT`) on the runner to the URL
of the cache. A run-controller passes it on to its Jobs. At the start of each tf run, the runner:

1. calls `GET /nix/nix-cache-info` on the cache. When the cache does not answer with a 2xx status within 1 second, the
   runner logs a warning with the endpoint and the error, and skips the next two steps. Tofu and Nix then download from
   their public sources.
2. writes a tofu CLI config file that points both provider registries at the cache. The file keeps the content of the
   file in `TF_CLI_CONFIG_FILE`, if one is set.
3. adds the cache to `extra-substituters` in `NIX_CONFIG`.

A cache that goes down after this check still fails the `tofu init` of the run.

## What it caches

| Path | Upstream | Served without asking the upstream for |
|---|---|---|
| `/opentofu/v1/providers/…` | `https://registry.opentofu.org/v1/providers/…` | version lists: 1 hour; download info: 90 days |
| `/terraform/v1/providers/…` | `https://registry.terraform.io/v1/providers/…` | version lists: 1 hour; download info: 90 days |
| `/opentofu/github/…` | provider release downloads on github.com | 90 days |
| `/terraform/releases/…` | `https://releases.hashicorp.com/…` | 90 days |
| `/nix/…` | `https://cache.nixos.org/…` | 90 days; a 404 is not stored |

The cache removes a file that no request used for 7 days. When the stored files reach `RUNNER_CACHE_MAX_SIZE`, it
removes the least recently used ones. When an upstream fails, the cache serves its stored copy, even an expired one.
Any other path returns 403.

The cache does not weaken any checks. Tofu verifies each provider zip against the shasum and the signature from the
registry, and Nix verifies each package against the signing key of cache.nixos.org.

## Requirements

- **Network:** direct HTTPS access to registry.opentofu.org, registry.terraform.io, github.com,
  releases.hashicorp.com and cache.nixos.org. nginx ignores `HTTPS_PROXY` and `NO_PROXY`, so the cache cannot run in a
  network that reaches the internet only through a proxy. It uses the first `nameserver` of `/etc/resolv.conf`, over
  IPv4. To trust your own CA, mount a bundle with the public CAs and yours at `/etc/ssl/certs/ca-certificates.crt`.
- **URL:** the cache must be served at the root of its host, such as `http://runner-cache:8080`. It rewrites the
  download URLs in the registry responses to absolute paths, so a path prefix breaks them.
- **Disk:** a volume at `/cache`, writable for uid 2000, which the image runs as. Set `RUNNER_CACHE_MAX_SIZE` a little
  below the size of the volume, because downloads in progress also take space there. The container also needs a
  writable `/tmp`.
- **Memory:** nginx serves stored files from the kernel's page cache, which counts toward the memory limit of the
  container. Give it a generous limit, so that the files that runs use often stay in memory.

## Configuration

| Env | Default | Meaning |
|---|---|---|
| `RUNNER_CACHE_DIR` | `/cache` | Directory of the stored files |
| `RUNNER_CACHE_LISTEN` | `8080` | Port or address to listen on, in the syntax of nginx `listen` |
| `RUNNER_CACHE_MAX_SIZE` | `10g` | Size limit of the stored files, in nginx syntax such as `20g` |

## Deploy on Kubernetes

Run one replica with its own volume and a Service, in the namespace of the run-controller:

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: runner-cache
  namespace: meshstack-runner
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 20Gi
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: runner-cache
  namespace: meshstack-runner
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: runner-cache
  template:
    metadata:
      labels:
        app: runner-cache
    spec:
      securityContext:
        fsGroup: 2000
      containers:
        - name: runner-cache
          image: ghcr.io/meshcloud/building-block-runner-cache:<version>
          env:
            - name: RUNNER_CACHE_MAX_SIZE
              value: 18g
          ports:
            - name: http
              containerPort: 8080
          readinessProbe:
            httpGet: { path: /healthz, port: http }
          livenessProbe:
            httpGet: { path: /healthz, port: http }
          resources:
            requests: { memory: 1Gi }
            limits: { memory: 4Gi }
          volumeMounts:
            - name: cache
              mountPath: /cache
      volumes:
        - name: cache
          persistentVolumeClaim:
            claimName: runner-cache
---
apiVersion: v1
kind: Service
metadata:
  name: runner-cache
  namespace: meshstack-runner
spec:
  selector:
    app: runner-cache
  ports:
    - name: http
      port: 8080
      targetPort: http
```

Then set the endpoint on the run-controller container:

```yaml
containers:
  - name: run-controller
    env:
      - name: RUNNER_TF_CACHE_ENDPOINT
        value: http://runner-cache.meshstack-runner.svc.cluster.local:8080
```

Run-controllers in other namespaces of the same cluster can use the same cache. Point their `RUNNER_TF_CACHE_ENDPOINT`
at this Service, and allow traffic to port 8080 from their namespaces if NetworkPolicies restrict it. If the Jobs use
an HTTP proxy, add the host of the cache to their `NO_PROXY`.

## Monitoring

`GET /metrics` returns Prometheus metrics:

| Metric | Labels | Meaning |
|---|---|---|
| `building_block_runner_cache_requests_total` | `kind`, `result` | Number of requests |
| `building_block_runner_cache_serve_duration_seconds` | `kind`, `result` | Histogram of the time until the response was sent |

`kind` is `provider-versions`, `provider-download`, `provider-zip` or `nix`. `result` is `hit`, `miss`, `stale`, or
`error` for a status of 500 or more. Each response also has an `X-Cache-Status` header. The cache has no metric for
the disk it uses; the volume stats of the kubelet show it.

## Development

The flake in this directory builds the cache. `packages.<system>.default` is the start script `runner-cache`, and
`packages.<system>.nginx` is nginx alone. Other repositories use it as
`github:meshcloud/building-block-runner?dir=cache`. The [`Dockerfile`](Dockerfile) builds the image from the flake.

[`test-image.sh`](test-image.sh) starts an image the way a cluster runs it and checks every route, a `tofu init`
through the cache and `/metrics`. It needs docker, curl and jq. It runs the tofu and Prometheus images that
[`test-images.Dockerfile`](test-images.Dockerfile) names. Nothing builds that file; it exists so that Dependabot
updates these images:

```sh
docker buildx build --load -t runner-cache:test cache
cache/test-image.sh runner-cache:test
```

CI runs this test on amd64 and arm64 for each pull request that changes `cache/`. A release tag also pushes the image.
