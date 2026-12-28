# MiBeeBell — fnOS native package

Non-Docker packaging for fnOS (飞牛): one static linux/arm64 binary
(`CGO_ENABLED=0`, embedded web UI, pure-Go SQLite), managed by the fnOS app
center. Verified on-device (install → app-center-managed lifecycle →
ingest/auth smoke) alongside natively-installed ecosystem apps.

## Layout (fnpack native template)

```
manifest               appname=mibee-bell, platform=arm (aarch64)
ICON.PNG ICON_256.PNG  MiBeeBell icon (violet bell + cyan clapper —
                       deliberately distinct from the NVR logo)
config/privilege       run-as: package (dedicated system user)
config/resource        {}
cmd/main               start/stop/status + first-boot config generation
app/bin/mibee-bell     the binary (built by build.sh)
app/ui/                desktop launcher config + icons (URL mode, port 9080)
```

First boot generates `${TRIM_PKGVAR}/bell.yaml` (TRIM_PKGVAR =
`/vol1/@appdata/mibee-bell`) bound to `0.0.0.0:9080` (IPv4 only unless the
install wizard's IPv6 switch is turned on). Since v0.2.1 the first-run web
setup wizard sets the admin password (CLI alternative: `mibee-bell
hash-password -password …`). Ingest tokens, channels and rules all live in
that same yaml / database; edit + restart (stop, then start — the CLI has no
restart verb) to apply.

## Build

```
bash deploy/fnos/build.sh <version>     # from repo root
# then where fnpack exists (the fnOS box):
fnpack build -d deploy/fnos/out/mibee-bell
sudo appcenter-cli install-fpk <out>.fpk
sudo appcenter-cli start mibee-bell
```
