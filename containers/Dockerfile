# builder builds the binary from a clean clone; prebuilt takes bin/runner-linux-<arch> of task container:build.
ARG BINARY=builder
# snapshot runs the meshstack provider of the provider's main for every module, which only images of main do.
ARG MESHSTACK_PROVIDER=released

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:cf40e1b34de12ac6ed54971f02603801f1ae6071e4cf469d34af8b5f7ac5be3b AS builder

RUN apk add --no-cache git

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

# The whole context with .git, so that go build stamps the version and the revision of a clean checkout.
COPY . .

ARG TAGS=""
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -tags "${TAGS}" -trimpath -buildvcs=true -ldflags "-s -w" -o runner ./cmd/runner

FROM scratch AS prebuilt
ARG TARGETARCH
COPY bin/runner-linux-${TARGETARCH} /app/runner

FROM ${BINARY} AS binary

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS base

RUN apk upgrade --no-cache && \
    apk add --no-cache ca-certificates bash

# 0777 lets the non-root user add certificates to the truststore.
RUN addgroup -S meshcloud -g 2000 && adduser -SD meshcloud -u 2000 -G meshcloud && \
    chmod 0777 /etc/ssl/certs /usr/local/share/ca-certificates

ENV CUSTOM_CA_CERTS_PATH=/usr/local/share/ca-certificates
ENV RUNNER_METRICS_PORT=2112
EXPOSE 2112

COPY --chown=meshcloud:meshcloud --chmod=755 containers/entrypoint.sh /app/entrypoint.sh

WORKDIR /app
USER 2000
ENTRYPOINT ["/app/entrypoint.sh", "/app/runner"]

FROM base AS runner

COPY --from=binary --chown=meshcloud:meshcloud --chmod=755 /app/runner /app/runner

ARG FOR_TYPES=""
ENV RUNNER_DISPATCHER_FOR_TYPES=${FOR_TYPES}

FROM base AS tf-base

USER root
RUN apk add --no-cache git jq openssh curl xz coreutils && \
    mkdir -m 0755 /nix /opt/nix-tools && chown meshcloud:meshcloud /nix /opt/nix-tools
USER 2000

# Single-user nix lets a run install packages with `nix profile add nixpkgs#<package>`;
# the registry pins nixpkgs to containers/nix/flake.lock, so that needs no nixpkgs download.
# The runner uses the tofu of that nixpkgs for every terraformVersion it satisfies.
# /opt/nix-tools/bin holds the wrappers of containers/nix/tools, which fetch their package on first use.
ARG TARGETARCH
ARG NIX_VERSION=2.34.7
ARG NIX_INSTALL_SHA256=e9d447ce3d2ff62d7ff9cb6ef401de6fa8acb148839dd00f7271945d7b638b14
ENV PATH="/home/meshcloud/.nix-profile/bin:/opt/nix-tools/bin:${PATH}"
RUN --mount=type=bind,source=containers/nix,target=/tmp/nix \
  set -eux; \
  curl -fsSL -o /tmp/nix-install "https://releases.nixos.org/nix/nix-${NIX_VERSION}/install"; \
  echo "${NIX_INSTALL_SHA256}  /tmp/nix-install" | sha256sum -c -; \
  if [ "${TARGETARCH:-}" = "arm64" ]; then \
    export NIX_CONFIG=$'sandbox = false\nfilter-syscalls = false'; \
  fi; \
  sh /tmp/nix-install --no-daemon --yes --no-channel-add; \
  rm -f /tmp/nix-install; \
  mkdir -p "$HOME/.config/nix"; \
  echo 'experimental-features = nix-command flakes' > "$HOME/.config/nix/nix.conf"; \
  nix registry pin nixpkgs "$(jq -r '.nodes.nixpkgs.locked | "github:\(.owner)/\(.repo)/\(.rev)?narHash=\(.narHash | @uri)"' /tmp/nix/flake.lock)"; \
  ln -s "$(nix flake metadata --json nixpkgs | jq -r .path)" /nix/var/nix/gcroots/nixpkgs; \
  nix profile add nixpkgs#opentofu; \
  tofu version; \
  /tmp/nix/lazy-tools.sh /tmp/nix/tools /opt/nix-tools/bin /opt/nix-tools/used; \
  /tmp/nix/clean.sh

COPY --chown=meshcloud:meshcloud --chmod=644 containers/known_hosts /app/known_hosts
ENV SSH_KNOWN_HOSTS=/app/known_hosts

COPY --from=binary --chown=meshcloud:meshcloud --chmod=755 /app/runner /app/runner

FROM tf-base AS tf-released

FROM tf-base AS tf-snapshot
USER root
COPY --from=ghcr.io/meshcloud/terraform-provider-meshstack:main /terraform-provider-meshstack /opt/tf/meshstack-provider-snapshot/terraform-provider-meshstack
COPY --chmod=644 containers/dev-override.tfrc /opt/tf/dev-override.tfrc
USER 2000
ENV TF_CLI_CONFIG_FILE=/opt/tf/dev-override.tfrc
# The smoke tests on meshcloud-dev run these images, and the k8s dispatcher passes no log level to a run pod.
ENV RUNNER_LOG_LEVEL=debug

FROM tf-${MESHSTACK_PROVIDER} AS tf

# Last, so that tf-block-runner and building-block-runner share the nix layer.
ARG FOR_TYPES=""
ENV RUNNER_DISPATCHER_FOR_TYPES=${FOR_TYPES}
