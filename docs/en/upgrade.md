# Upgrade and Migration Guide

[中文](../upgrade.md) | **English**

> For v0.x → v0.x. The core principles of upgrading: **separate data from configuration, database migrations only ever add (never modify), always back up before upgrading**.

## 1. Before upgrading: back up (mandatory)

MiBeeBell's entire state comes down to two things:

| Item | Location | Notes |
|---|---|---|
| Configuration | `config.yaml` (install.sh puts it in `/opt/mibee-bell/`; Docker keeps it inside the volume at `/data/`; a path can also be given via `-config`) | Password hash, AI settings, ingest switches, etc.; channels/rules live in the DB — changes made on the Settings page are written back to the corresponding sections of this file automatically |
| Data | The SQLite database (`mibee-bell.db` by default, changeable via `storage.path`) | Events / notifications / deliveries / rules / channels / silences / escalation timers |

Backup methods (pick one):

```bash
# Method A: cold backup with the service stopped (safest)
systemctl stop mibee-bell
cp -a /opt/mibee-bell /backup/mibee-bell-$(date +%F)     # the directory holds config.yaml + mibee-bell.db
systemctl start mibee-bell

# Method B: hot backup without stopping (SQLite online backup, good consistency)
sqlite3 /opt/mibee-bell/mibee-bell.db ".backup /backup/mibee-bell-$(date +%F).db"
cp /opt/mibee-bell/config.yaml /backup/

# Docker (named volume bell-data): stop the containers, then pack up the volume
docker compose -f deploy/compose.cn.yml stop
docker run --rm -v bell-data:/data -v "$PWD":/backup alpine \
  tar -czf /backup/mibee-bell-$(date +%F).tgz -C /data .
docker compose -f deploy/compose.cn.yml start
```

> Compose volume names carry the project prefix (e.g. `deploy_bell-data`); whatever `docker volume ls` shows is authoritative.

fnOS app form: copying the entire app data directory is enough (the upgrade itself never clears data; the backup is your rollback safety net in case the upgrade fails).

## 2. Upgrading

### 2.1 fnOS

App Center → MiBeeBell → Upgrade (or manually install the new fpk on top). The data directory is preserved automatically; once the upgrade finishes, open the Web UI to confirm the version (Settings page footer or `/healthz`).

### 2.2 Binary

If you installed with install.sh ([user guide](user-guide.md) §1.2), **running it again is the upgrade**:

```bash
curl -fsSL <install.sh URL> | sudo sh                        # upgrade to the latest stable version
curl -fsSL <install.sh URL> | sudo sh -s -- --version 0.2.0  # upgrade to a specific version
```

The script stops the service → verifies the download → replaces the binary (the old one is kept as `/opt/mibee-bell/mibee-bell.bak`) → starts and probes `/healthz`; configuration and database are untouched.

Manual replacement:

```bash
# 1. Back up (see §1)
# 2. Replace the binary
mv mibee-bell mibee-bell.old
mv mibee-bell-<new-version> mibee-bell && chmod +x mibee-bell
# 3. Restart
systemctl restart mibee-bell
# 4. Verify
curl -s http://127.0.0.1:9080/healthz       # version string + liveness
journalctl -u mibee-bell -n 50               # startup logs: migration runs, channel loading
```

Database migrations run automatically at startup (the schema only ever adds — new columns carry defaults, new tables are standalone); data from older versions needs no manual conversion. **Rollback**: stop the service → restore the old binary (for install.sh installs that is `mibee-bell.bak`) → restore the database file backed up in §1 (because the schema only ever adds, the old binary reading a newer database usually still works after the new version has run, but restoring the backup is safest) → start.

### 2.3 Docker

```bash
docker compose -f deploy/compose.cn.yml pull
docker compose -f deploy/compose.cn.yml up -d
```

Leave the data volumes (config + db) untouched and they are preserved. To pin a version, change the image tag from `latest` to `X.Y.Z`; rollback = switch back to the old tag and `up -d` again (here too, backing up the in-volume database per §1 first is recommended).

## 3. Notes between versions

- **During v0.x**: the `/api/v1/*` admin endpoints may take breaking changes (the only in-ecosystem consumers are the MiBeeScout app and the Web UI, adapted in lockstep); **the ingest endpoints have been a stable external contract since v0.1** (fields are only added, semantics never changed), so upgrades will not break your sender scripts.
- **Rule/silence condition expressions (`match.expr`) and mixed versions**: rows with an expression written by a newer version carry a reserved key `__bell_expr__` inside `tags`. If, during a rolling cluster upgrade, an older-version node (one that does not understand expressions) reads such a row, that selector **fails closed** (the rule does not match, the silence does not apply) — this is deliberate, to keep an "expression silence" from degrading into a "silence everything" on old nodes; things return to normal once the rolling upgrade completes. Rolling back to a version without expression support works the same way: rules/silences with expressions stay disabled; to have them take effect, upgrade back, or strip the expression and save it separately. The UI never displays that reserved key.
- Missing keys in the config file fall back to defaults automatically, so upgrades need no manual config merging; saving from the Settings page writes the new keys back.
- **Cooldown deferral (migration 007, `cooldown_deferrals`)**: the new version parks alerts that recur after resolving inside a cooldown window and re-sends them when the window ends (no longer dropped; see [pipeline.md](pipeline.md) §2.3). After rolling back, the old binary does not know this table — whatever deferrals are parked at that moment are simply not delivered (consistent with the old version's "drop outright" behavior, no errors occur), the table itself can stay, and it works again once you upgrade back.
- **Recovery notification flag (migration 008, `notifications.resolved`)**: history is backfilled from the paired events at upgrade time, so old "recoveries" in the Notification Center immediately show as ✅ Resolved. Note two **externally visible behavior changes**: ① in push titles, recoveries change to `✅【已恢复】…` (no longer `❌【错误】…`) — downstream systems that do secondary filtering by the title prefix should adjust in step (webhook consumers can instead watch the new `resolved` field); ② the webhook payload's `dedup_key`, previously always an empty string (a defect), now carries the real dedup key, so recoveries close the matching incident in PagerDuty/Opsgenie. After a rollback the old binary does not read this column; no side effects.
- Before upgrading, read the **Breaking / Notes** section of the Release Notes.
- Retention-based cleanup keeps running as usual; an upgrade does not replay historical data cleanup.

## 4. Migrating to a new machine

1. Install the same (or a newer) version of MiBeeBell on the new machine (binary / fpk / Docker, any form);
2. Stop the new machine's service → copy the old machine's `config.yaml` + `mibee-bell.db` into place on the new machine → start;
3. Verify: Web login, "Send test" on a notification channel, the rule list is complete;
4. Point senders (scripts / Alertmanager / Bark URLs, etc.) at the new machine; the old machine can stay around as a fallback for a night of observation, then be taken offline.

Cross-architecture moves (e.g. x86 → ARM) are just as easy: the binary is CGO-free and SQLite is a single file — just copy them over.

## 5. Export/import (the human-readable form of backup)

How to export configuration in the current version:

- **Rules/channels**: simply `GET /api/v1/rules` and `GET /api/v1/channels` (credential fields masked as `***`) for a JSON snapshot to review by hand or archive;
- **Rebuilding a clean instance**: turn the rules/channels from the JSON back into the same-named config.yaml sections (first-boot seed syntax); a fresh instance imports them automatically on first start;
- **Credential encryption**: `mibee-bell encrypt-config` generates/rotates the encryption key for the config file (encrypted channel credentials at rest depend on it).

> The originally designed `mibee-bell export` one-shot reverse-export-to-YAML subcommand is not implemented yet (see the architecture.md §6 design draft); API export stands in for now.
