# Setting Up the Orchestrator

This guide starts the Orchestrator and Prometheus with Docker Compose. The
Orchestrator serves its API and Sentinel updates over TLS.

> **TLS needs the first release after 0.2.0.** Version 0.2.0 has no TLS. It
> ignores the `AEGIS_TLS_*` variables and serves plain HTTP. The image tag below
> is `0.2.0`: use the first release with TLS instead.

## 1. Check what you need

- Docker with Docker Compose 2.23.1 or newer (`docker compose version`)
- `openssl` (3.0 or newer) and `curl`

Run every command in this guide as the same user, in the same terminal.

## 2. Create a folder and three secrets

Use a folder outside the source repository, so the secrets are never committed
or copied into an image build.

| Secret | What it is for | Who has it |
| --- | --- | --- |
| Lab key | Sentinels use it to prove who they are. | The Orchestrator and every Sentinel |
| Session secret | The Orchestrator uses it to sign Sentinel sessions and admin tokens. | Only the Orchestrator |
| Admin password | You use it to log in to the admin API. | Only you |

The Orchestrator does not create any of them. Run these commands **once**.
Running them again replaces your secrets.

```bash
mkdir -p ~/aegis/secrets
cd ~/aegis
chmod 700 secrets

openssl rand -hex 32 > secrets/lab.key
chmod 644 secrets/lab.key

(umask 077; {
  echo "AEGIS_SESSION_SECRET=$(openssl rand -hex 32)"
  echo "AEGIS_ADMIN_PASSWORD=$(openssl rand -hex 16)"
} > .env)
```

The key file is readable (`644`) because the Orchestrator does not run as root.
The session secret and the admin password live in `.env`, readable only by you.
The private folder (`700`) stops other users on the host from reaching it.

Copy `secrets/lab.key` to each Sentinel, at the path set by `lab_key_path` in its
configuration. Use a secure method such as `scp`.

## 3. Create the certificate

Sentinels check the Orchestrator's certificate, so they know they talk to the
real one. You make a small lab CA and a certificate signed by it. Sentinels trust
the CA file, `ca.pem`.

Use the address or name the Sentinels use to reach the Orchestrator. List every
one in `TLS_SAN`. From a checkout of the repository, run:

```bash
make tls-certs TLS_SAN=IP:192.168.1.10,DNS:aegis.lab.local TLS_OUT=$HOME/aegis/secrets/tls
```

Without the repository, run these `openssl` commands in `~/aegis` instead.

Create the CA **once**. The `if` stops this command from replacing a CA that
already exists. A new CA would leave every Sentinel trusting the old one:

```bash
mkdir -p secrets/tls
cd secrets/tls

if [ -e ca.pem ] && [ -e ca.key ]; then
  echo "ca.pem and ca.key already exist; keeping the CA"
elif [ -e ca.pem ] || [ -e ca.key ]; then
  echo "only one of ca.pem and ca.key exists: restore the other one, or remove both to make a new CA" >&2
else
  (umask 077
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -keyout ca.key -out ca.pem -days 3650 \
    -subj "/CN=Aegis Lab CA" \
    -addext basicConstraints=critical,CA:TRUE \
    -addext keyUsage=critical,keyCertSign,cRLSign
  )
  chmod 600 ca.key
  chmod 644 ca.pem
fi
cd ../..
```

Issue the server certificate each time you re-issue it. Change the
`subjectAltName` line to your own addresses. This needs `ca.key` in
`secrets/tls`:

```bash
cd secrets/tls

(umask 077
rm -f server.key server.pem
openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
  -keyout server.key -out server.csr \
  -subj "/CN=aegis-orchestrator" \
  -addext "subjectAltName=IP:192.168.1.10,DNS:aegis.lab.local" \
  -addext extendedKeyUsage=serverAuth

openssl x509 -req -in server.csr -CA ca.pem -CAkey ca.key \
  -set_serial 0x$(openssl rand -hex 16) -days 825 \
  -copy_extensions copyall -out server.pem
)

rm server.csr
chmod 640 server.key
chmod 644 server.pem
cd ../..
```

You can use a certificate from your own CA instead. Its names must still match
what the Sentinels use.

| File | Where it goes |
| --- | --- |
| `ca.pem` | Every Sentinel. See the Sentinel guide. |
| `server.pem`, `server.key` | The Orchestrator container, as read-only mounts. |
| `ca.key` | An offline backup only. Never mount it. Whoever has it can pose as the Orchestrator. |

The Orchestrator does not run as root, so it must be able to read `server.key`.
Find the user and group of `aegis` in the image, then give the key to them. Run
these from `~/aegis`:

```bash
cd ~/aegis
docker run --rm --entrypoint id dougdomingos/aegis-orchestrator:0.2.0 aegis
sudo chown UID:GID secrets/tls/server.key
```

Replace `UID` and `GID` with the numbers printed by the first command. The key
keeps mode `640`, so other users on the host still cannot read it.

## 4. Create the Compose file

Save this as `~/aegis/compose.yaml`:

```yaml
name: aegis

services:
  orchestrator:
    image: dougdomingos/aegis-orchestrator:0.2.0 # TLS needs the first release after 0.2.0
    init: true
    restart: unless-stopped
    environment:
      AEGIS_LAB_KEY: /run/secrets/lab.key
      AEGIS_TLS_CERT: /run/secrets/tls/server.pem
      AEGIS_TLS_KEY: /run/secrets/tls/server.key
      AEGIS_SESSION_SECRET: ${AEGIS_SESSION_SECRET:?create it in the .env file}
      AEGIS_ADMIN_PASSWORD: ${AEGIS_ADMIN_PASSWORD:?create it in the .env file}
    ports:
      - "8080:8080" # Admin API
      - "9090:9090" # Sentinel policy updates (gRPC)
    volumes:
      - ./secrets/lab.key:/run/secrets/lab.key:ro,Z
      - ./secrets/tls/server.pem:/run/secrets/tls/server.pem:ro,Z
      - ./secrets/tls/server.key:/run/secrets/tls/server.key:ro,Z
      - orchestrator-data:/var/lib/aegis
    healthcheck:
      test: ["CMD", "wget", "--no-check-certificate", "-q", "-O", "/dev/null", "https://127.0.0.1:8080/health"]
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
      - ./secrets/tls/ca.pem:/etc/prometheus/ca.pem:ro,Z

configs:
  prometheus:
    content: |
      global:
        scrape_interval: 15s
      scrape_configs:
        - job_name: aegis-orchestrator
          metrics_path: /metrics
          scheme: https
          tls_config:
            ca_file: /etc/prometheus/ca.pem
            server_name: aegis.lab.local
          static_configs:
            - targets: ["orchestrator:8080"]

volumes:
  orchestrator-data:
  prometheus-data:
```

- The `Z` option lets the container read the key on systems that use SELinux,
  such as Fedora.
- The health check skips the certificate check because it only tests that the
  Orchestrator is running. The `wget` in the image cannot load a CA file.
- Prometheus reaches the Orchestrator as `orchestrator`, which is not in the
  certificate. `server_name` tells it which name to check. Set it to one of the
  `DNS:` names in `TLS_SAN`, or to the IP address if you used only `IP:`.
- Prometheus uses port 9091 on the host because the Orchestrator uses 9090.
- Prometheus finds the Orchestrator by its Compose service name. In the
  Prometheus container, `localhost` would mean Prometheus itself.

The admin user is `admin`. To pick another name, add `AEGIS_ADMIN_USERNAME` to
`environment`. Every admin request needs a token (step 6). Only `/health`,
`/metrics`, the login and the Sentinel routes work without one.

## 5. Start and check

```bash
docker compose up -d --wait
curl --cacert secrets/tls/ca.pem https://192.168.1.10:8080/health
```

Use an address from `TLS_SAN`. The second command should print
`{"status":"ok"}`.

Open <http://localhost:9091/targets> on the same host. After about 15 seconds,
`aegis-orchestrator` should be **UP**. Its graphs stay empty until the first
policy is sent to a Sentinel.

## 6. Log in

Exchange the admin password for a token. Run this from `~/aegis`:

```bash
. ./.env
TOKEN=$(curl -fsS --cacert secrets/tls/ca.pem -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"$AEGIS_ADMIN_PASSWORD\"}" \
  https://192.168.1.10:8080/auth/login | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
```

Send it with every admin request as `-H "Authorization: Bearer $TOKEN"`. It
lasts as long as a Sentinel session (`AEGIS_SESSION_TTL`, 24 hours by default).
Log in again when requests start returning `401`.

## 7. Add machines

Create `machines.csv` with the addresses of your machines. Keep the first line
as shown. The lab may be blank.

```csv
ip,name,lab
192.168.1.20,lab1-pc01,lab1
```

Import it:

```bash
curl -f -H 'Content-Type: text/csv' -H "Authorization: Bearer $TOKEN" \
  --data-binary @machines.csv \
  --cacert secrets/tls/ca.pem https://192.168.1.10:8080/machines/import
```

## Fix common problems

Read the Orchestrator's messages with `docker compose logs orchestrator`.

| Message or problem | Fix |
| --- | --- |
| `create it in the .env file` | Put `AEGIS_SESSION_SECRET` and `AEGIS_ADMIN_PASSWORD` in `.env`, beside `compose.yaml`. |
| `AEGIS_SESSION_SECRET is required` | Pass the secret to the container, as in the Compose file above. |
| `AEGIS_ADMIN_PASSWORD is required` | Pass the password to the container, as in the Compose file above. |
| `401` with `authentication required` | The request has no token, or it expired. Log in again (step 6). |
| `401` with `invalid username or password` | Check the username and that the password matches `AEGIS_ADMIN_PASSWORD` in `.env`. |
| `AEGIS_LAB_KEY is required` | Set it to `/run/secrets/lab.key`, the file's path **inside the container**. |
| `no such file or directory` for the key | Make `AEGIS_LAB_KEY` match the path on the right side of the volume line. |
| `AEGIS_TLS_CERT is required` | Set `AEGIS_TLS_CERT` and `AEGIS_TLS_KEY` as in the Compose file above. |
| `invalid AEGIS_TLS_CERT` with `permission denied` | Run the `chown` command in step 3 on `server.key`. On SELinux, also keep `Z` in the volume line. |
| `tls: private key does not match public key` | `server.pem` and `server.key` come from different runs. Copy both from the same one. |
| `is a directory` for the key | The key was missing, so Docker made a folder. Run `docker compose down`, then `sudo rmdir secrets/lab.key`. Create the key and start again. |
| `permission denied` for the key | Run `chmod 644 secrets/lab.key`. On SELinux, also keep `Z` in the volume line. |
| `key file must be hex-encoded` | The file must hold only the output of `openssl rand -hex 32`. |
| `key file must decode to exactly 32 bytes` | The key is the wrong length. It must be 64 hex characters. |
| Prometheus shows the Orchestrator as `DOWN` | Check that the target is `orchestrator:8080`, not `localhost:8080`. Also check that `server_name` is in `TLS_SAN` and that `ca.pem` is mounted. |

After changing `.env`, `compose.yaml` or the key file, run
`docker compose up -d --force-recreate`.

## Keep it safe

- **Keep all three secrets across restarts.** Back them up somewhere private.
- **Changing the session secret** makes every Sentinel log in again and ends
  every admin token.
- **Changing the admin password** takes a restart:
  `docker compose up -d --force-recreate`. Tokens issued before it keep working
  until they expire.
- **Changing the lab key** means copying the new key to every Sentinel and
  restarting it.
- **Keep `ca.key` offline.** Back it up somewhere private. You need it only to
  issue a new certificate.
- **Back up the `orchestrator-data` volume.** It holds the database.
- **Do not run `docker compose down -v`** unless you want to erase that database.
  Plain `docker compose down` keeps it.

## Re-issuing the certificate

Run the same `make tls-certs` command again, or the second `openssl` block in
step 3 (**Issue the server certificate**) if you have no repository, when the Orchestrator's address
changes or the certificate nears its end date (825 days). Put `ca.key` back in
the output folder first. The command keeps the existing CA and writes a new
`server.pem` and `server.key`. Sentinels keep their `ca.pem`, so you do not
touch them. The new `server.key` belongs to you again, so repeat the `chown`
command from step 3 on it. Then run `docker compose up -d --force-recreate`.

If you lose `ca.key`, make a new CA. Every Sentinel then needs the new `ca.pem`.

## Turn TLS off

Set `AEGIS_TLS_REQUIRED: "false"` and remove the certificate lines to serve plain
HTTP and gRPC. **Session tokens then cross the network unencrypted, and anyone on
it can take over a Sentinel's session.** Use this only on a network you fully
trust. Each Sentinel needs `"allow_insecure": "true"` and `http://` addresses.

Also undo the TLS lines in the Compose file: use `http://127.0.0.1:8080/health`
in the health check without `--no-check-certificate`, and remove `scheme`,
`tls_config` and the `ca.pem` mount from Prometheus.
