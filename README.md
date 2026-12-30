# xnetd

xnetd connects rootless Podman containers to existing host bridges. Containers share the host network’s address pool and Aardvark DNS. Each account has an explicit list of permitted networks.

**License:** Apache-2.0  
**Copyright:** © 2026 James Braid  
**Language:** Go 1.27+  
**Build:** Static (`CGO_ENABLED=0`), no build tags, `-trimpath`

## Upgrading from OCI hooks

This branch supports the Netavark driver only. Use 1.1.0 as the transition release. It supports both attachment methods. Keep that release installed while migrating each workload.

1. Install the 1.1.0 daemon, socket and driver. Test a temporary driver container on the same bridge with a different address.
2. Stop the old container with its hooks in place. Recreate it with the named network and its original addresses. Check DNS, reachability and restart behavior.
3. Confirm there are no remaining hook-managed containers or records in the old `cfg` and `netns` directories under the state directory. Remove only xnetd’s hook definitions and hook binary.
4. Install the driver-only release. Keep the `plugin` state and the host bridge intact.

## Installation

### 1. Get the Binaries

Set `XNETD_ARCHIVE` to the path of the downloaded release archive for your architecture.

```bash
tar -xzf "$XNETD_ARCHIVE"
sudo install -D -m 0755 xnetd /usr/local/bin/xnetd
sudo install -D -m 0755 netavark-xnetd /usr/local/libexec/netavark/netavark-xnetd
```

### 2. Install systemd units

```bash
# Socket activation for xnetd daemon
sudo install -D -m 0644 deploy/xnetd.socket /etc/systemd/system/xnetd.socket
sudo install -D -m 0644 deploy/xnetd.service /etc/systemd/system/xnetd.service

# Reload systemd
sudo systemctl daemon-reload
```

### 3. Configure xnetd

Each account may join only its named networks. An empty list permits cleanup of its recorded attachments. Missing accounts are skipped.

Create `/etc/xnetd/config.toml`:

```toml
[users]
myuser = ["mynet"]

[paths]
# Paths to podman network drivers
netavark = "/usr/lib/podman/netavark"
aardvark = "/usr/lib/podman/aardvark-dns"

[libnetwork]
# Rootful podman's network config and run directories
network_config_dir = "/etc/containers/networks"
network_run_dir = "/run/containers/networks"

[runtime]
# Where xnetd stores attachment state
state_dir = "/run/xnetd"
socket = "/var/lib/xnetd/sock"
```

For a fresh installation, run `sudo systemctl enable --now xnetd.socket`. For a socket upgrade stop `xnetd.socket` and `xnetd.service` together before replacing the units, then reload systemd and start the socket again.

Rootless Podman mounts a private `/run` before launching Netavark. The supplied socket listens at `/var/lib/xnetd/sock`.

### Optional per-account files

Set `users_dir = "/etc/xnetd/users.d"` at the top of the main file, before any table. Put one account’s grants in each file. For example, `myuser.toml` can contain `networks = ["mynet"]`.

Keep the directory and its parents under administrator control. Use root ownership, mode 0755 on the directory and 0644 or stricter on regular files. The loader ignores symlinks to grant files, group- or world-writable files, and files over 64 KiB.

Write a temporary file with a different suffix and rename it into place. Run `systemctl try-reload-or-restart xnetd.service` and check the journal for the reload result. An idle service reads the files on first use.

- A missing directory contributes no grants. A directory error rejects the load. A failed reload keeps the last working policy.
- An invalid file or unknown account is skipped. If a UID occurs in both sources, it gets no new attachments, even if its file is invalid.
- Revocation blocks new attachments after reload. It leaves existing connections up and lets the owner detach. Stop workloads before deleting an account or reusing its name or UID.

### 4. Configure Rootless Podman

In `~/.config/containers/containers.conf` (or `/etc/containers/containers.conf`):

```toml
[network]
netavark_plugin_dirs = ["/usr/local/libexec/netavark"]
```

If you already use plugins, append the directory to your existing list.

## Host Requirements

- **podman** (tested on 5.8): Container runtime
- **netavark** (tested on 1.17): Network driver with bridge support
- **aardvark-dns** (v1.0+): Embedded DNS
- **xnetd**: This daemon

The supplied system service runs xnetd as root on the bridge host. Run each workload with rootless Podman under its own service account.

## Netavark driver usage

As an allowed user, create a local network that refers to a host bridge. The host administrator creates `mynet` first.

```bash
podman network create --driver netavark-xnetd --opt rootful_network=mynet shared
podman run --network shared --name app myimage:latest
```

For static addresses, use `--network shared:ip=10.0.0.42,ip6=fd00::42`. Set subnets, DNS and routing on the host bridge.

The driver supports one attachment per host bridge and namespace. It requires the standard Podman runtime layout under `/run/user/<uid>/netns`. Published ports and extra per-container driver options are unsupported. Test coverage uses Podman 5.8 and Netavark 1.17.

Check daemon logs with the following command.

```bash
journalctl -u xnetd -f
```

## Development

Clone the repo and build:

```bash
git clone https://github.com/jamesbraid/podman-xnetd.git
cd podman-xnetd
go build -o xnetd ./cmd/xnetd
go build -o netavark-xnetd ./cmd/netavark-xnetd
```

Run unit tests:

```bash
go test ./...
```

The privileged integration and pressure suites run on disposable hosts. Follow the build, boot and test commands in `.github/workflows/ci.yml`.
