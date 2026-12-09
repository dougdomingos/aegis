# Setting Up the Sentinels

A Sentinel runs on each lab machine and applies the rules sent by the
Orchestrator. Repeat this guide on every machine.

First, follow [Setting Up the Orchestrator](setting-up-the-orchestrator.md).

> **TLS needs the first release after 0.2.0.** Version 0.2.0 has no TLS and
> rejects the `tls_ca_path`, `tls_server_name` and `allow_insecure` keys. The
> installer link in step 5 names `v0.2.0`: use the first release with TLS
> instead.

## 1. Check what you need

- A 64-bit Intel or AMD Linux machine with systemd, and administrator (`sudo`) access
- An IPv4 address that does not change
- The Orchestrator's IP address
- The IP address of a DNS server, such as the lab's router. DNS turns site names
  into addresses.

The machine must be able to reach ports 8080 and 9090 on the Orchestrator.
Both connections are encrypted with TLS. The Sentinel checks the Orchestrator's
certificate against `ca.pem`, which you copy in step 4.

On Ubuntu, Debian or Mint, install the required tools:

```bash
sudo apt-get update
sudo apt-get install -y curl nftables
```

Find the machine's IPv4 address. It is the number after `src`:

```bash
ip -4 route get 8.8.8.8
```

## 2. Register the machine

The Orchestrator only accepts machines it knows. Add this machine's address to
`machines.csv` and import it, as shown in
[Add machines](setting-up-the-orchestrator.md#7-add-machines).

## 3. Copy the lab key

On the Orchestrator host, replace `USER` and `MACHINE_IP`, then run:

```bash
scp ~/aegis/secrets/lab.key USER@MACHINE_IP:lab.key
```

On the lab machine, run this from your home folder:

```bash
cd ~
sudo install -d -m 755 /etc/aegis
sudo install -m 600 -o root -g root lab.key /etc/aegis/lab.key
rm lab.key
```

## 4. Copy the CA certificate

The Orchestrator's certificate is checked against `ca.pem`. This file is public,
not a secret. On the Orchestrator host, run:

```bash
scp ~/aegis/secrets/tls/ca.pem USER@MACHINE_IP:ca.pem
```

On the lab machine, run this from your home folder:

```bash
cd ~
sudo install -m 644 -o root -g root ca.pem /etc/aegis/ca.pem
rm ca.pem
```

Copy `ca.pem`, never `ca.key`. Put `ca.pem` in the lab image too, so new
machines have it.

## 5. Install the Sentinel

Download the installer and read it before running it:

```bash
curl -fLO https://github.com/dougdomingos/aegis/releases/download/v0.2.0/install.sh
less install.sh
sudo bash install.sh
```

It checks the download before installing. On a new machine, it does not start
the Sentinel yet.

## 6. Set the addresses

```bash
sudo nano /etc/aegis/sentinel.json
```

Change these lines and leave the others alone. Use your own addresses. The host
in `orchestrator_url` and `propagation_address` must be one of the names in the
certificate:

```json
  "orchestrator_url": "https://192.168.1.10:8080",
  "tls_ca_path": "/etc/aegis/ca.pem",
  "propagation_address": "192.168.1.10:9090",
  "dns_upstream_servers": ["192.168.1.1"],
```

Use a real DNS server address, not one that starts with `127.`.

Two more settings are optional:

- `"tls_server_name": "aegis.lab.local"` checks that name instead of the host in
  the URL. Use it when you reach the Orchestrator by a name that is not in the
  certificate.
- `"allow_insecure": "true"` allows an `http://` address and turns TLS off.
  **Session tokens then cross the network unencrypted.** Use it only on a network
  you fully trust, with `AEGIS_TLS_REQUIRED=false` on the Orchestrator.

## 7. Start and check

```bash
sudo systemctl enable --now aegis-sentinel
sudo journalctl -u aegis-sentinel -n 30 --no-pager
```

Look for `machine authenticated` and `propagation connected`.

On the Orchestrator host, this should show the machine as `CONNECTED`. Use the
`ca.pem` generated there, for example `~/aegis/secrets/tls/ca.pem`, and the
admin token from
[Log in](setting-up-the-orchestrator.md#6-log-in):

```bash
curl --cacert ~/aegis/secrets/tls/ca.pem -H "Authorization: Bearer $TOKEN" \
  https://192.168.1.10:8080/machines/
```

**Do not continue until both checks pass.**

## 8. Send site lookups through the Sentinel

The Sentinel can only apply site rules if the machine asks it for site
addresses. The installer does not change this setting for you.

**Before continuing, know the risk:** site names will stop working whenever the
Sentinel is stopped. This includes a restart while the Orchestrator is
unreachable, because the Sentinel must log in first. Keep another way to reach
the machine, such as its keyboard and screen.

**If the machine reboots while the Orchestrator is unreachable, it starts with no
Aegis network rules.** It applies them again after it can log in.

These steps are for Ubuntu and Mint desktops that use NetworkManager and
systemd-resolved. Run them once:

```bash
sudo cp -P /etc/resolv.conf /etc/aegis/resolv.conf.backup
printf '[main]\ndns=none\n' | sudo tee /etc/NetworkManager/conf.d/aegis-dns.conf
sudo systemctl disable --now systemd-resolved
sudo rm /etc/resolv.conf
echo 'nameserver 127.0.0.1' | sudo tee /etc/resolv.conf
sudo systemctl reload NetworkManager
getent hosts example.com
```

The last command should print an address. If a policy is already active, use a
site it allows.

## Fix common problems

Read the messages with `sudo journalctl -u aegis-sentinel -n 50 --no-pager`.

| Message or problem | Fix |
| --- | --- |
| `'nft' is required but not installed` | Install `nftables`, then run the installer again. |
| `only x86_64 (amd64) is published` | This release does not support the machine's processor. |
| `failed to read key file` | Put the key at `/etc/aegis/lab.key`. |
| `authentication rejected by the orchestrator` | Check that the key matches the Orchestrator's, and that this machine's IP address was imported. |
| `certificate signed by unknown authority` | `/etc/aegis/ca.pem` is not the CA that signed the certificate. Copy the right `ca.pem` and restart. |
| `certificate is valid for ..., not ...` | The host in `orchestrator_url` or `propagation_address` is not in the certificate. Use a listed name, set `tls_server_name`, or re-issue the certificate. |
| `x509: cannot validate certificate for <ip> because it doesn't contain any IP SANs` | The certificate has only `DNS:` names, but the Sentinel connects by IP address. Add an `IP:` name and re-issue the certificate, or use the DNS name in the addresses, or set `tls_server_name`. |
| `invalid tls_ca_path` | `/etc/aegis/ca.pem` is missing, unreadable, or holds no certificate. Copy it again as in step 4. |
| `orchestrator_url must use https unless allow_insecure is true` | Use an `https://` address. Set `allow_insecure` only if you turned TLS off on the Orchestrator. |
| `orchestrator is unreachable` | Check the address, the firewall and that the Orchestrator is running. |
| `address already in use` | Run `sudo ss -lntup 'sport = :53'`. Stop the other program using `127.0.0.1:53`. |
| Site names do not work | Run `systemctl status aegis-sentinel`. If it will not start, undo step 8 as shown below. |
| A browser ignores a blocked-site rule | Turn off the browser's "secure DNS" (DNS over HTTPS) setting. |

The Sentinel tries again every 2 seconds after a failed start. After changing
its settings or key, run `sudo systemctl restart aegis-sentinel`.

## Update

Download and run the installer from the newer release. It keeps your settings
and restarts the Sentinel.

## Remove

First, undo step 8 if you did it:

```bash
sudo rm /etc/resolv.conf
sudo cp -P /etc/aegis/resolv.conf.backup /etc/resolv.conf
sudo rm -f /etc/NetworkManager/conf.d/aegis-dns.conf
sudo systemctl enable --now systemd-resolved
sudo systemctl reload NetworkManager
```

Then remove the Sentinel. Stopping it alone does **not** remove its network
rules, so the `nft` command is needed. It prints an error if no rules were active,
which is safe to ignore.

```bash
sudo systemctl disable --now aegis-sentinel
sudo nft delete table inet aegis
sudo rm -f /usr/local/bin/aegis-sentinel /etc/systemd/system/aegis-sentinel.service
sudo rm -rf /etc/aegis /var/lib/aegis
sudo systemctl daemon-reload
```
