# Upgrading a production DiscoPanel install (native systemd, Proxmox LXC)

This guide is for an install like the Proxmox community-script LXC: DiscoPanel
runs as a native binary under systemd, Minecraft servers run as Docker
containers on the same LXC.

| Item | Typical location |
| --- | --- |
| Binary | `/opt/discopanel/discopanel-linux-amd64` |
| systemd unit | `/etc/systemd/system/discopanel.service` |
| Database | `/opt/discopanel/data/discopanel.db` (+ `-wal`, `-shm` once upgraded) |
| Server files | `/opt/discopanel/data/servers/<name>_<id>/` |
| Backups | `/opt/discopanel/backups/` |

Nothing in this upgrade renames, moves or converts server directories,
server IDs, container names or backups. The only data change is the database
schema migration, which is automatic and preceded by an automatic backup.

> **Do not run the community script's "update" action afterwards.** It rebuilds
> DiscoPanel from the upstream repository and would replace this fork's binary.

---

## 1. Build the binary (on your PC, not on the server)

Requires Docker Desktop (or any Docker with BuildKit). From the repository root:

```sh
docker build --platform linux/amd64 -f docker/Dockerfile.discopanel \
  --target native-binary --output type=local,dest=dist .
```

Result: `dist/discopanel-linux-amd64` (glibc, needs glibc ≥ 2.34; Debian 12 and
13 are fine). Record its checksum:

```sh
sha256sum dist/discopanel-linux-amd64          # Linux / WSL / Git Bash
certutil -hashfile dist\discopanel-linux-amd64 SHA256   # Windows cmd
```

If the frontend step fails with "JavaScript heap out of memory", give Docker
Desktop more memory (4 GB+) or pass `--build-arg NODE_BUILD_HEAP_MB=2048`.

## 2. Pre-flight checks on the server (read-only)

```sh
systemctl cat discopanel          # note ExecStart, WorkingDirectory, Environment=, TimeoutStopSec
/opt/discopanel/discopanel-linux-amd64 -version 2>/dev/null || true
df -h /opt/discopanel             # need free space ≥ 2 × size of discopanel.db + room for backups
ls -la /opt/discopanel/data/      # confirm discopanel.db is here
docker ps --format '{{.Names}}\t{{.Status}}'
```

If the unit sets `DISCOPANEL_DATA_DIR` and `DISCOPANEL_HOST_DATA_PATH`, they
must be the same path (or `DISCOPANEL_HOST_DATA_PATH` absent). The panel runs
natively, so no path translation is needed.

## 3. Back up (panel stopped)

Pick a quiet time. Stopping the panel stops the Minecraft servers it manages
(except servers marked *detached*), exactly as the old version did — but the
new version gives each server up to `docker.stop_timeout` (default 120 s) to
save the world instead of killing it after 5 seconds.

```sh
# 1. Tell players, then stop servers cleanly from the panel (recommended),
#    or let the panel stop them in step 2.
# 2. Stop the panel
systemctl stop discopanel
systemctl is-active discopanel        # must print "inactive"

# 3. Back up the panel state (small)
TS=$(date +%Y%m%d-%H%M%S)
mkdir -p /opt/discopanel/upgrade-backup-$TS
cp -a /opt/discopanel/discopanel-linux-amd64 /opt/discopanel/upgrade-backup-$TS/
cp -a /opt/discopanel/data/discopanel.db* /opt/discopanel/upgrade-backup-$TS/
cp -a /opt/discopanel/config.yaml /opt/discopanel/upgrade-backup-$TS/ 2>/dev/null || true
cp -a /etc/systemd/system/discopanel.service /opt/discopanel/upgrade-backup-$TS/
sqlite3 /opt/discopanel/upgrade-backup-$TS/discopanel.db "PRAGMA integrity_check;"   # expect: ok

# 4. Back up world data that has no other backup (e.g. Project Infinity).
#    Servers must be stopped while copying.
tar -C /opt/discopanel/data/servers -czf /opt/discopanel/backups/pre-upgrade-<server-dir>-$TS.tar.gz <server-dir>
```

Keep `upgrade-backup-$TS` until you are sure you will not roll back.

## 4. Adjust the systemd stop timeout

The panel now waits for servers to save on shutdown. systemd must wait at
least `stop_timeout + 45 s` before killing it (default 90 s is too short):

```sh
systemctl edit discopanel
# add:
# [Service]
# TimeoutStopSec=4min
systemctl daemon-reload
```

## 5. Install the new binary

Copy `dist/discopanel-linux-amd64` to the server (e.g. `scp` to `/root/`), then:

```sh
sha256sum /root/discopanel-linux-amd64          # must match step 1
install -m 0755 /root/discopanel-linux-amd64 /opt/discopanel/discopanel-linux-amd64
systemctl start discopanel
journalctl -u discopanel -n 100 --no-pager
```

On first start you should see:

- `[migrate] Schema change detected; database backed up to .../discopanel.db.pre-migrate-YYYYMMDD-HHMMSS.bak`
- `[migrate] Migration complete`
- `DiscoPanel ... starting (data_dir=..., database=..., ...)`

If the migration fails the panel exits and the log names the backup file.
Nothing is deleted automatically: old `discopanel.db.pre-migrate.bak` files
are left untouched and new backups never overwrite old ones.

## 6. Verify

```sh
curl -s http://127.0.0.1:8080/api/v1/health     # {"status":"ok","database":"ok","docker":"ok",...}
```

- Log in with your existing account.
- Every server is listed with its old name; server directories unchanged.
- Start Project Infinity, connect with a client, check the world is intact.
- Check that scheduled tasks (backups/restarts) are still listed.
- Run a manual backup from the panel; a new file appears in `backups/` and no
  existing file is replaced.

`"status":"degraded"` (HTTP 200) means Docker is unreachable; HTTP 503 means
the database is unreachable.

## 7. Rollback

The old binary works with the upgraded database only if no new columns are
required by it — to be safe, roll back the database together with the binary.

```sh
systemctl stop discopanel
cp -a /opt/discopanel/upgrade-backup-<TS>/discopanel-linux-amd64 /opt/discopanel/
# Keep the upgraded DB aside, never delete it:
mkdir -p /opt/discopanel/rollback-aside-$(date +%Y%m%d-%H%M%S)
mv /opt/discopanel/data/discopanel.db* /opt/discopanel/rollback-aside-*/
cp -a /opt/discopanel/upgrade-backup-<TS>/discopanel.db* /opt/discopanel/data/
systemctl start discopanel
```

Changes made in the panel after the upgrade (new servers, settings) are not in
the restored database; their server directories stay on disk.
`TimeoutStopSec=4min` can stay — it is harmless for the old version.

## Notes

- **WAL mode.** The upgraded database uses SQLite WAL. Copy the database only
  with the panel stopped, and always copy `discopanel.db-wal` and
  `discopanel.db-shm` together with `discopanel.db`. Keep the database on local
  disk, not on NFS/SMB.
- **New config keys** (all optional, see `config.example.yaml`):
  `docker.stop_timeout` (120), `docker.cleanup_orphans` (`safe`|`off`),
  `storage.host_data_path` (only for running the panel itself in Docker).
- **Orphan cleanup** (`safe`) only removes *stopped* containers carrying
  DiscoPanel labels that belong to no server or module in the database. It
  never touches running containers or containers without DiscoPanel labels.
  Set `cleanup_orphans: off` to disable it entirely.
- **Recovery key.** On startup the panel writes `data/recovery.key` and prints
  it to the journal (upstream behaviour). Treat both as secrets.

## Running the panel itself in Docker (optional, not needed for this LXC)

```sh
docker build --platform linux/amd64 -f docker/Dockerfile.discopanel -t discopanel-veda:upgrade .
```

Mount the host data directory at the **same path** inside the container so the
absolute server paths already stored in the database stay valid, and do not set
`DISCOPANEL_HOST_DATA_PATH`:

```yaml
services:
  discopanel:
    image: discopanel-veda:upgrade
    restart: unless-stopped
    stop_grace_period: 4m
    network_mode: host
    environment:
      DISCOPANEL_STORAGE_DATA_DIR: /opt/discopanel/data
      DISCOPANEL_DATABASE_PATH: /opt/discopanel/data/discopanel.db
      DISCOPANEL_STORAGE_BACKUP_DIR: /opt/discopanel/backups
    volumes:
      - /opt/discopanel/data:/opt/discopanel/data
      - /opt/discopanel/backups:/opt/discopanel/backups
      - /var/run/docker.sock:/var/run/docker.sock
```

Mounting the Docker socket gives the panel root-equivalent control of the host.
Only run one panel instance (native or container) against a database at a time.
