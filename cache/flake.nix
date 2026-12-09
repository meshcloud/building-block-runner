{
  description = "runner-cache: an nginx that caches the providers and Nix packages of tf runs";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { self, nixpkgs }:
    let
      forAllSystems = nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-linux" "x86_64-darwin" "aarch64-darwin" ];
    in
    {
      packages = forAllSystems (system:
        let
          pkgs = import nixpkgs { inherit system; };

          nginx = pkgs.nginxMainline.override {
            modules = [ pkgs.nginxModules.njs ];
            withStream = false;
            withMail = false;
            withPerl = false;
            withImageFilter = false;
            withSlice = false;
            withDebug = false;
          };

          src = pkgs.lib.fileset.toSource {
            root = ./.;
            fileset = pkgs.lib.fileset.unions [ ./runner-cache.sh ./nginx.conf ./metrics.js ];
          };
          runner-cache = pkgs.writeShellApplication {
            name = "runner-cache";
            # A static busybox provides sh, awk and sed on Linux, which keeps the image small. macOS has them.
            runtimeInputs = [ nginx ] ++ pkgs.lib.optional pkgs.stdenv.hostPlatform.isLinux pkgs.pkgsStatic.busybox;
            text = ''exec sh ${src}/runner-cache.sh "$@"'';
          };
        in
        {
          inherit nginx;
          default = runner-cache;
        });
    };
}
