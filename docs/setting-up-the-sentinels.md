# Setting Up the Sentinels

A Sentinel runs on each lab machine and applies the rules sent by the
Orchestrator. Repeat this guide on every machine.

First, follow [Setting Up the Orchestrator](setting-up-the-orchestrator.md).

## 1. Check what you need

- A 64-bit Intel or AMD Linux machine with systemd, and administrator (`sudo`) access
- An IPv4 address that does not change
- The Orchestrator's IP address
- The IP address of a DNS server, such as the lab's router. DNS turns site names
  into addresses.

The machine must be able to reach ports 8080 and 9090 on the Orchestrator.
These connections are not encrypted, so use a trusted network.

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
[Add machines](setting-up-the-orchestrator.md#5-add-machines).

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

## 4. Install the Sentinel

Download the installer and read it before running it:

```bash
curl -fLO https://github.com/dougdomingos/aegis/releases/download/v0.2.0/install.sh
less install.sh
sudo bash install.sh
```

It checks the download before installing. On a new machine, it does not start
the Sentinel yet.

## 5. Set the addresses

```bash
sudo nano /etc/aegis/sentinel.json
```

Change these three lines and leave the others alone. Use your own addresses:

```json
  "orchestrator_url": "http://192.168.1.10:8080",
  "propagation_address": "192.168.1.10:9090",
  "dns_upstream_servers": ["192.168.1.1"],
```

Use a real DNS server address, not one that starts with `127.`.

## 6. Start and check

```bash
sudo systemctl enable --now aegis-sentinel
sudo journalctl -u aegis-sentinel -n 30 --no-pager
```

Look for `machine authenticated` and `propagation connected`.

On the Orchestrator host, `curl http://localhost:8080/machines/` should show the
machine as `CONNECTED`.

**Do not continue until both checks pass.**

## 7. Send site lookups through the Sentinel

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
| `orchestrator is unreachable` | Check the address, the firewall and that the Orchestrator is running. |
| `address already in use` | Run `sudo ss -lntup 'sport = :53'`. Stop the other program using `127.0.0.1:53`. |
| Site names do not work | Run `systemctl status aegis-sentinel`. If it will not start, undo step 7 as shown below. |
| A browser ignores a blocked-site rule | Turn off the browser's "secure DNS" (DNS over HTTPS) setting. |

The Sentinel tries again every 2 seconds after a failed start. After changing
its settings or key, run `sudo systemctl restart aegis-sentinel`.

## Update

Download and run the installer from the newer release. It keeps your settings
and restarts the Sentinel.

## Remove

First, undo step 7 if you did it:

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
