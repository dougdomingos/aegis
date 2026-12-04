# Setting Up the Orchestrator

This guide starts the Orchestrator and Prometheus with Docker Compose.

## 1. Check what you need

- Docker with Docker Compose 2.23.1 or newer (`docker compose version`)
- `openssl` and `curl`

Run every command in this guide as the same user, in the same terminal.

## 2. Create a folder and two secrets

Use a folder outside the source repository, so the secrets are never committed
or copied into an image build.

| Secret | What it is for | Who has it |
| --- | --- | --- |
| Lab key | Sentinels use it to prove who they are. | The Orchestrator and every Sentinel |
| Session secret | The Orchestrator uses it to sign login tokens. | Only the Orchestrator |

The Orchestrator does not create either secret. Run these commands **once**.
Running them again replaces your secrets.

```bash
mkdir -p ~/aegis/secrets
cd ~/aegis
chmod 700 secrets

openssl rand -hex 32 > secrets/lab.key
chmod 644 secrets/lab.key

(umask 077; echo "AEGIS_SESSION_SECRET=$(openssl rand -hex 32)" > .env)
```

The key file is readable (`644`) because the Orchestrator does not run as root.
The private folder (`700`) stops other users on the host from reaching it.

Copy `secrets/lab.key` to each Sentinel, at the path set by `lab_key_path` in its
configuration. Use a secure method such as `scp`.

## 3. Create the Compose file

Save this as `~/aegis/compose.yaml`:

```yaml
name: aegis

services:
  orchestrator:
    image: dougdomingos/aegis-orchestrator:0.2.0
    init: true
    restart: unless-stopped
    environment:
      AEGIS_LAB_KEY: /run/secrets/lab.key
      AEGIS_SESSION_SECRET: ${AEGIS_SESSION_SECRET:?create it in the .env file}
    ports:
      - "8080:8080" # Admin API
      - "9090:9090" # Sentinel policy updates (gRPC)
    volumes:
      - ./secrets/lab.key:/run/secrets/lab.key:ro,Z
      - orchestrator-data:/var/lib/aegis
    healthcheck:
      test: ["CMD", "wget", "-q", "-O", "/dev/null", "http://127.0.0.1:8080/health"]
      interval: 10s
      timeout: 3s
      retries: 5
      start_period: 10s

  prometheus:
    image: prom/prometheus:v3.16.0
    restart: unless-stopped
    ports:
      - "127.0.0.1:9091:9090"
    configs:
      - source: prometheus
        target: /etc/prometheus/prometheus.yml
    volumes:
      - prometheus-data:/prometheus

configs:
  prometheus:
    content: |
      global:
        scrape_interval: 15s
      scrape_configs:
        - job_name: aegis-orchestrator
          metrics_path: /metrics
          static_configs:
            - targets: ["orchestrator:8080"]

volumes:
  orchestrator-data:
  prometheus-data:
```

- The `Z` option lets the container read the key on systems that use SELinux,
  such as Fedora.
- Prometheus uses port 9091 on the host because the Orchestrator uses 9090.
- Prometheus finds the Orchestrator by its Compose service name. In the
  Prometheus container, `localhost` would mean Prometheus itself.

**The admin API has no login.** Anyone who can reach port 8080 can change rules.
Allow ports 8080 and 9090 only from trusted networks. Sentinels need both.

## 4. Start and check

```bash
docker compose up -d --wait
curl http://localhost:8080/health
```

The second command should print `{"status":"ok"}`.

Open <http://localhost:9091/targets> on the same host. After about 15 seconds,
`aegis-orchestrator` should be **UP**. Its graphs stay empty until the first
policy is sent to a Sentinel.

## 5. Add machines

Create `machines.csv` with the addresses of your machines. Keep the first line
as shown. The lab may be blank.

```csv
ip,name,lab
192.168.1.20,lab1-pc01,lab1
```

Import it:

```bash
curl -f -H 'Content-Type: text/csv' --data-binary @machines.csv \
  http://localhost:8080/machines/import
```

## Fix common problems

Read the Orchestrator's messages with `docker compose logs orchestrator`.

| Message or problem | Fix |
| --- | --- |
| `create it in the .env file` | Put `AEGIS_SESSION_SECRET` in `.env`, beside `compose.yaml`. |
| `AEGIS_SESSION_SECRET is required` | Pass the secret to the container, as in the Compose file above. |
| `AEGIS_LAB_KEY is required` | Set it to `/run/secrets/lab.key`, the file's path **inside the container**. |
| `no such file or directory` for the key | Make `AEGIS_LAB_KEY` match the path on the right side of the volume line. |
| `is a directory` for the key | The key was missing, so Docker made a folder. Run `docker compose down`, then `sudo rmdir secrets/lab.key`. Create the key and start again. |
| `permission denied` for the key | Run `chmod 644 secrets/lab.key`. On SELinux, also keep `Z` in the volume line. |
| `key file must be hex-encoded` | The file must hold only the output of `openssl rand -hex 32`. |
| `key file must decode to exactly 32 bytes` | The key is the wrong length. It must be 64 hex characters. |
| Prometheus shows the Orchestrator as `DOWN` | Check that the target is `orchestrator:8080`, not `localhost:8080`. |

After changing `.env`, `compose.yaml` or the key file, run
`docker compose up -d --force-recreate`.

## Keep it safe

- **Keep both secrets across restarts.** Back them up somewhere private.
- **Changing the session secret** makes every Sentinel log in again.
- **Changing the lab key** means copying the new key to every Sentinel and
  restarting it.
- **Back up the `orchestrator-data` volume.** It holds the database.
- **Do not run `docker compose down -v`** unless you want to erase that database.
  Plain `docker compose down` keeps it.
