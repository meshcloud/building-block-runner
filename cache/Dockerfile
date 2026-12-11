FROM nixos/nix:2.36.0@sha256:746280551ddc1c72177d1a597c05eacac86dfaa18d5d649bf86411278bcd5470 AS build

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
