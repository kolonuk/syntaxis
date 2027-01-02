# Back up and restore

Use this to keep a copy of a Syntaxis install, and to bring it back on a new machine after the old one is lost or replaced.

## Terms

- **Install folder**: the folder `scripts/install.sh` was run in. It holds `.env` and `docker-compose.yml`.
- **Master key**: the `SYNTAXIS_MASTER_KEY` line in `.env`. It encrypts every stored secret and every two-factor seed. A copy of the database cannot be read without it, and a wrong key is not noticed until something fails to decrypt.
- **Workspace volume**: a Docker volume that holds the files of one session, named `syntaxis-ws-u<user id>-s<session id>`. Sessions made before version 0.3.0 share one per user, `syntaxis-ws-u<user id>`.
- **Backup folder**: what `scripts/backup.sh` writes.

## What a backup holds

| File | Holds |
| --- | --- |
| `syntaxis.db` | Everything Syntaxis keeps: accounts, sessions, notes, settings, the audit log, and the secrets and two-factor seeds in encrypted form. |
| `env` | A copy of `.env`: the settings, the image versions and the master key. |
| `volumes/syntaxis-ws-u….tar` | The files in one workspace volume. |
| `MANIFEST` | The date, the Syntaxis version and the image names. |
| `SHA256SUMS` | A checksum of every other file. |

Not included: Docker images (the installer pulls them again), the sandbox DNS volume (rebuilt on start) and running sandboxes (sessions that were running stop).

## Back up

Run this on the machine where Syntaxis is running, while it runs.

1. Go to the install folder and write the backup:

   ```sh
   cd ~/syntaxis
   sudo sh scripts/backup.sh ~/syntaxis-backup
   ```

   Without a folder name it writes `./syntaxis-backup-<date>`. It refuses a folder that is not empty.

2. Copy the backup folder to another machine or to external storage, for example `rsync -a ~/syntaxis-backup/ backup-host:syntaxis-backup/`.
3. Treat the folder as private as the server. It holds the master key in `env`.

To check a copy later: `cd syntaxis-backup && sha256sum -c SHA256SUMS`.

To back up on a schedule, add a root cron entry that runs the same command, for example every Sunday at 03:00:

```sh
0 3 * * 0 cd /home/you/syntaxis && sh scripts/backup.sh /srv/backups/syntaxis-$(date +\%F)
```

`scripts/update.sh` also backs up the database before every update, inside the data volume. That copy is for rollback only and is lost with the machine.

## Restore on a new machine

Use a new install. Restoring replaces the database and the workspace volumes.

Needs: a Linux machine that meets the [requirements](getting-started.md#requirements), `git`, and the backup folder copied onto it.

1. Copy the backup folder to the new machine, for example to `~/syntaxis-backup`.
2. Read the version from `MANIFEST` (the `version:` line, for example `v0.2.2`) and get the code at that version:

   ```sh
   git clone https://github.com/kolonuk/syntaxis
   cd syntaxis
   git checkout v0.2.2
   ```

3. Put the backup's settings in place. The installer keeps an existing `.env`, so the old master key and settings are used:

   ```sh
   sudo cp ~/syntaxis-backup/env .env
   sudo chmod 600 .env
   ```

4. Install, with the same version. This installs Docker, gVisor, the firewall units and the update service, and starts an empty instance. It prints no admin link, because the accounts come from the backup:

   ```sh
   sudo sh scripts/install.sh --yes --version v0.3.1
   ```

   If the old install was built from source (it was installed without `--version`; `MANIFEST` then shows `dev` and a commit), check out that commit in step 2 and leave `--version` out here. The installer builds the images, which takes longer.

5. Restore:

   ```sh
   sudo sh scripts/restore.sh ~/syntaxis-backup
   ```

   It checks every file against `SHA256SUMS`, checks that `.env` has the backup's master key, stops Syntaxis, replaces the database and the workspace volumes, starts Syntaxis and waits until it is healthy.

6. Open the chat app and sign in with an old account and its old two-factor code. Open **Health** in the admin app and check it shows no `security.master-key` error. Open **Updates** and check the update service is running.
7. Open a restored session. Its files appear in the **Files** view once its sandbox runs: open the session's terminal, or send a message. The sandbox then starts on the restored workspace volume.

If the machine has a new address, set `SYNTAXIS_BASE_URL` (and `SYNTAXIS_ADMIN_URL`) in `.env` and run `sudo docker compose up -d`.

### If the master key is wrong

- `scripts/restore.sh` stops with "the master key in .env is not the backup's" and changes nothing. Copy the backup's `env` over `.env` (step 3), run the installer again (step 4) and restore.
- If a server is started with another key over a restored database, it starts and refuses to store any new secret, but signing in with two-factor fails because the seed cannot be decrypted. **Health** and `docker compose exec syntaxis syntaxis doctor` report an error, `security.master-key`. Put the backup's `env` back as `.env` and run `sudo docker compose up -d --force-recreate syntaxis`.

## Change the master key

Do this if the key may have been seen by someone else. It moves everything the key encrypts (secrets, connections, two-factor seeds, provider keys, signing keys, shared links) to a new one.

1. Make a backup: `sudo sh scripts/backup.sh`. It needs the old key, so keep the two together.
2. Stop Syntaxis: `sudo docker compose stop syntaxis`. A running server would go on using the old key.
3. Write both keys to files in a private folder. `65532` is the user Syntaxis runs as in its container.

   ```sh
   sudo install -d -m 700 /root/syntaxis-keys
   sudo sh -c "sed -n 's/^SYNTAXIS_MASTER_KEY=//p' .env > /root/syntaxis-keys/old"
   sudo sh -c "docker compose run --rm --no-deps -T syntaxis keygen > /root/syntaxis-keys/new"
   sudo chown -R 65532:65532 /root/syntaxis-keys
   ```

4. Change the key:

   ```sh
   sudo docker compose run --rm --no-deps -T -v /root/syntaxis-keys:/keys:ro syntaxis rotate-key /keys/old /keys/new
   ```

   It prints how many values it moved. It is all or nothing: if it reports an error, the database is unchanged and still belongs to the old key. A value listed as "left as it was" could not be read with the old key either; enter it again in the app.
5. Put the contents of `/root/syntaxis-keys/new` after `SYNTAXIS_MASTER_KEY=` in `.env`, then run `sudo docker compose up -d`.
6. Sign in and check that **Health** shows no master key error. Then delete `/root/syntaxis-keys`.

## By hand

The scripts run these steps. Replace `IMAGE` with the sandbox image from `.env` (`SYNTAXIS_SANDBOX_IMAGE`); it has `sh` and `tar`, which the Syntaxis image does not.

- Back up the database: `docker compose exec -T syntaxis syntaxis backup /data/backup.db`, then copy `/data/backup.db` out of the data volume with a throwaway container (`docker run --rm --user 0 -v <data volume>:/d IMAGE cat /d/backup.db > syntaxis.db`) and delete it there. The data volume is the one mounted at `/data` in the Syntaxis container (`docker inspect`).
- Back up a workspace volume: `docker run --rm --user 0 -v VOLUME:/w:ro IMAGE tar -C /w -cpf - . > VOLUME.tar`.
- Restore the database: stop Syntaxis (`docker compose stop syntaxis`), then `docker run --rm --user 0 -v <data volume>:/d -v "$PWD":/b:ro IMAGE sh -c 'cp /b/syntaxis.db /d/syntaxis.db && rm -f /d/syntaxis.db-wal /d/syntaxis.db-shm && chown 65532:65532 /d/syntaxis.db'`.
- Restore a workspace volume: `docker volume create --label io.syntaxis.managed=true --label io.syntaxis.user=<id> VOLUME`, then `docker run --rm -i --user 0 -v VOLUME:/w IMAGE tar -C /w -xpf - < VOLUME.tar`.
- Start again: `docker compose up -d`.

`--user 0` is needed because the sandbox image runs as an ordinary user and could not write the volumes.
