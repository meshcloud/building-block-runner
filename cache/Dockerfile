FROM nixos/nix:2.34.7@sha256:bf1d938835ab96312f098fa6c2e9cab367728e0aad0646ee3e02a787c80d8fb8 AS build

# The arm64 image builds under QEMU, where the Nix sandbox and its syscall filter fail.
RUN printf '%s\n' 'experimental-features = nix-command flakes' 'sandbox = false' 'filter-syscalls = false' >> /etc/nix/nix.conf

COPY . /src
RUN set -eu; \
  nix build --out-link /result path:/src; \
  nix build --out-link /cacert --inputs-from path:/src nixpkgs#cacert; \
  mkdir -p /image/nix/store /image/app /image/etc/ssl/certs /image/cache; \
  chown 2000:2000 /image/cache; \
  mkdir -m 1777 /image/tmp; \
  printf 'root:x:0:0::/:/sbin/nologin\n' > /image/etc/passwd; \
  printf 'root:x:0:\n' > /image/etc/group; \
  cp -a $(nix-store -qR /result) /image/nix/store/; \
  ln -s "$(readlink /result)/bin/runner-cache" /image/app/runner-cache; \
  cp -L /cacert/etc/ssl/certs/ca-bundle.crt /image/etc/ssl/certs/ca-certificates.crt

FROM scratch

LABEL org.opencontainers.image.source=https://github.com/meshcloud/building-block-runner

COPY --from=build /image/ /

USER 2000:2000
EXPOSE 8080
ENTRYPOINT ["/app/runner-cache"]
