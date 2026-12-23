{
  description = "Offline Go CLI for auditing startup context, tool outputs, token usage, and replay exposure";

  inputs = {
    nixpkgs.url = "github:nixos/nixpkgs/nixpkgs-unstable";
  };

  outputs =
    { self, nixpkgs }:
    let
      lib = nixpkgs.lib;
      systems = [
        "aarch64-darwin"
        "x86_64-darwin"
        "aarch64-linux"
        "x86_64-linux"
      ];
      forAllSystems = f: lib.genAttrs systems (system: f system (import nixpkgs { inherit system; }));
    in
    {
      packages = forAllSystems (
        _system: pkgs:
        let
          context-audit = pkgs.buildGoModule {
            pname = "context-audit";
            version = "0.1.0";

            src = lib.fileset.toSource {
              root = ./.;
              fileset = lib.fileset.unions [
                ./go.mod
                ./go.sum
                ./cmd
                ./internal
                ./LICENSE
                ./README.md
              ];
            };

            vendorHash = "sha256-fvYI+VJrgBH9GZKxRaUIILvKLS/hjpgNQAehcHEWvEA=";
            subPackages = [ "cmd/context-audit" ];

            env.CGO_ENABLED = 0;
            ldflags = [
              "-s"
              "-w"
            ];

            postInstall = ''
              install -Dm644 LICENSE "$out/share/licenses/context-audit/LICENSE"
              install -Dm644 README.md "$out/share/doc/context-audit/README.md"
            '';

            doInstallCheck = true;
            installCheckPhase = ''
              runHook preInstallCheck
              "$out/bin/context-audit" --help >/dev/null 2>&1
              runHook postInstallCheck
            '';

            meta = {
              description = "Offline Go CLI for auditing startup context, tool outputs, token usage, and replay exposure";
              homepage = "https://github.com/zydtiger/context-audit";
              license = lib.licenses.mit;
              platforms = systems;
              mainProgram = "context-audit";
            };
          };
        in
        {
          inherit context-audit;
          default = context-audit;
        }
      );

      checks = forAllSystems (
        system: _pkgs: {
          default = self.packages.${system}.default;
        }
      );
    };
}
