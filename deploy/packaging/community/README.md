# Community package channels (issue #64)

Starter packaging files pointing at the signed GitHub Release assets (full
`checksums.txt` ships with every release). Each channel below is
independent; publishing needs the corresponding org/account presence, which
is an owner-side step.

| channel | dir | status |
|---|---|---|
| Homebrew formula | `homebrew/` | **template** — darwin release assets land with the next release (v0.2.1 predates the darwin builds); pin version+sha256 then copy into the org tap repo (`homebrew-tap`, e.g. `Formula/mibee-bell.rb`) |
| AUR PKGBUILD | `aur/PKGBUILD` | ready for v0.2.1 (x86_64 + aarch64, hashes pinned) — publish with an AUR account as `mibee-bell-bin` |
| winget manifest | `winget/` | ready for v0.2.1 (portable exe, hash pinned) — submit as a PR to `microsoft/winget-pkgs` (`ManifestVersion` bump if the schema moved) |
| Chocolatey package | `chocolatey/` | ready for v0.2.1 (portable exe, hash pinned) — `choco pack` then push the .nupkg from a community.chocolatey.org account (first version is moderator-reviewed) |
| Nix flake | `nix/flake.nix` | ready for v0.2.1 on linux x86_64/aarch64 (hashes pinned) — darwin systems stay commented until `-darwin-*` release assets exist |

## Naming: `mibeebell` (canonical) / `mibee-bell` (alias)

`mibeebell` is the canonical product/package name; `mibee-bell` is the
search-safe container/package alias added so users typing either spelling find
the project. Both names are intentional — do not "fix" one into the other:

| surface | name |
|---|---|
| GitHub repo / main release tags | `MiBeeBell` / `vX.Y.Z`, assets `mibee-bell-*` |
| Legacy release tags (install.sh fallback) | `mibeebell-vX.Y.Z` |
| Container image (published today) | `ghcr.io/mi-bee-studio/mibee-bell`; Docker Hub `mibeestudio/mibeebell` (alias `mibeestudio/mibee-bell`) |
| Chocolatey / fleet plugin id | `mibeebell` (canonical) |
| AUR / Homebrew / Nix / fnOS | `mibee-bell-bin`, `mibee-bell`, `mibee-bell`, `mibee-bell` |
| winget | `Mi-Bee-Studio.MiBeeBell`, moniker `mibee-bell` |

Publishing additional packages/tags under the canonical `mibeebell` spelling
is an owner-side release action; this directory only keeps recipes and checks.

Refresh procedure per release:

1. take `version` + sha256 values from the release's `checksums.txt`;
2. bump `pkgver`/`PackageVersion`/`version` in each file (chocolatey: nuspec + install script; nix: flake `version` attr);
3. Homebrew/Nix: un-template the darwin URLs once those assets exist.
