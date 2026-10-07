{
  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

    flake-parts = {
      url = "github:hercules-ci/flake-parts";
      inputs.nixpkgs-lib.follows = "nixpkgs";
    };
  };

  outputs =
    inputs@{
      flake-parts,
      nixpkgs,
      ...
    }:
    flake-parts.lib.mkFlake { inherit inputs; } {
      systems = [
        "aarch64-linux"
        "x86_64-linux"
        "aarch64-darwin"
      ];

      perSystem =
        { lib, pkgs, ... }:
        let
          # Helpers Turnip runs as subprocesses. The package puts them on
          # PATH; elsewhere `turnip doctor` reports what is missing.
          helpers = with pkgs; [
            flac
            lame
            rsgain
          ];

          turnip = pkgs.buildGoModule rec {
            pname = "turnip";
            version = "0.0.1-dev";
            src = ./.;
            vendorHash = "sha256-9cH5d3C4gmRmLw4HzaNTv0u2cZAM1Ku2/6XQFFIMwKU=";
            subPackages = [ "cmd/turnip" ];
            ldflags = [
              "-s"
              "-w"
              "-X github.com/belak/turnip/internal/cli.Version=v${version}"
            ];
            env.CGO_ENABLED = 0;
            nativeBuildInputs = [ pkgs.makeWrapper ];
            nativeCheckInputs = helpers;
            postInstall = ''
              wrapProgram $out/bin/turnip \
                --prefix PATH : ${lib.makeBinPath helpers}
            '';
          };
        in
        {
          devShells.default = pkgs.mkShell {
            packages =
              with pkgs;
              [
                go
                gopls
                gotools
                golangci-lint
                just
                sqlc
                sqlite
                treefmt
                nixfmt
              ]
              ++ helpers;
          };

          packages = {
            default = turnip;
            inherit turnip;
          };
        };
    };
}
