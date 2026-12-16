# Community package recipe (issue #64). Darwin systems stay commented until
# goreleaser ships -darwin-* release assets (v0.2.1 predates the darwin
# builds); add them + pin sha256 from the release's checksums.txt, bump
# `version`, then `nix run github:Mi-Bee-Studio/MiBeeBell-packaging` (or
# copy this flake into the main repo root) works per platform.
{
  description = "MiBeeBell — self-hosted alert center for home labs (single static binary)";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";

  outputs = { self, nixpkgs }:
    let
      version = "0.2.1";
      # sha256 values come from the release's checksums.txt — never guess.
      assets = {
        x86_64-linux = {
          url = "https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download/v${version}/mibee-bell-amd64";
          sha256 = "342cfd5f74142638736c8396e29ee40636f24368348becc56349b6956b8f6eed";
        };
        aarch64-linux = {
          url = "https://github.com/Mi-Bee-Studio/MiBeeBell/releases/download/v${version}/mibee-bell-arm64";
          sha256 = "f47e679a56e2c674ac6d56d83154ba6e08b65396dd2ec969bca46a130b5ad1bd";
        };
        # x86_64-darwin = { url = "…/mibee-bell-darwin-amd64"; sha256 = "…"; };
        # aarch64-darwin = { url = "…/mibee-bell-darwin-arm64"; sha256 = "…"; };
      };
      systems = builtins.attrNames assets;
      pkgsFor = system: nixpkgs.legacyPackages.${system};
      pkgFor = system: pkgs: pkgs.stdenv.mkDerivation {
        pname = "mibee-bell";
        inherit version;
        src = pkgs.fetchurl assets.${system};
        dontUnpack = true;
        dontConfigure = true;
        dontBuild = true;
        doInstallCheck = true;
        installPhase = ''
          runHook preInstall
          install -Dm755 $src $out/bin/mibee-bell
          runHook postInstall
        '';
        installCheckPhase = ''
          $out/bin/mibee-bell --version >/dev/null
        '';
        meta = with pkgs.lib; {
          description = "Self-hosted alert center for home labs and small sites";
          longDescription = ''
            MiBeeBell is a self-hosted alert center: one static binary with a
            built-in web UI. It ingests alerts (MQTT, webhook, syslog, email),
            dedupes and correlates them into events, and routes notifications
            to IM robots, push, email, SMS and incident services.
          '';
          homepage = "https://github.com/Mi-Bee-Studio/MiBeeBell";
          license = licenses.agpl3Only;
          mainProgram = "mibee-bell";
          platforms = builtins.attrNames assets;
          sourceProvenance = with sourceTypes; [ binaryNativeCode ];
        };
      };
    in {
      packages = nixpkgs.lib.genAttrs systems
        (system: { default = pkgFor system (pkgsFor system); });
      apps = nixpkgs.lib.genAttrs systems
        (system: {
          default = {
            type = "app";
            program = "${pkgFor system (pkgsFor system)}/bin/mibee-bell";
          };
        });
    };
}
