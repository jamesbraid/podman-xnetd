# xnetd

xnetd connects rootless Podman containers to existing host bridges. Containers share the host network’s address pool and Aardvark DNS. Each account has an explicit list of permitted networks.

**License:** Apache-2.0  
**Copyright:** © 2026 James Braid  
**Language:** Go 1.27+  
**Build:** Static (`CGO_ENABLED=0`), no build tags, `-trimpath`

## Choose one attachment method per container

Use the Netavark driver for new containers. Podman manages DNS, reports the assigned addresses in `podman inspect` and supports live network changes. Existing OCI hook deployments can keep their annotations and `--network none`.

Both methods pass the network namespace to the host daemon over a Unix socket. The daemon calls Podman’s libnetwork, announces the addresses and records the attachment for cleanup. The kernel bridge carries traffic directly.

## OCI hook annotations

Containers specify which networks to attach via podman annotations:

- **`org.octanix.rootful_networks`** (required): CSV of network names  
  Example: `"ovn0,management"`

- **`org.octanix.static_ip.<network>`** (optional): CSV of IPv4/IPv6 addresses for a specific network  
  Example: `org.octanix.static_ip.ovn0=10.0.0.5,fd00::5`

- **`org.octanix.container_name`** (optional): DNS name for the container (defaults to the container ID)

## Installation

### 1. Get the Binaries

Download from [releases](https://github.com/jamesbraid/podman-xnetd/releases):

```bash
tar -xzf xnetd_1.1.0_linux_amd64.tar.gz
sudo install -D -m 0755 xnetd /usr/local/bin/xnetd
sudo install -D -m 0755 netavark-xnetd /usr/local/libexec/netavark/netavark-xnetd
```

### 2. Install OCI hooks if using annotations

```bash
sudo install -D -m 0755 oci-hook /usr/local/lib/xnet/oci-hook
# Hook definitions tell podman to run oci-hook on container lifecycle events
sudo install -D -m 0644 deploy/oci-hook.json /etc/containers/oci/hooks.d/xnetd-createruntime.json
sudo install -D -m 0644 deploy/oci-hook-poststop.json /etc/containers/oci/hooks.d/xnetd-poststop.json
```

### 3. Install Systemd Units

```bash
# Socket activation for xnetd daemon
sudo install -D -m 0644 deploy/xnetd.socket /etc/systemd/system/xnetd.socket
sudo install -D -m 0644 deploy/xnetd.service /etc/systemd/system/xnetd.service

# Reload systemd
sudo systemctl daemon-reload
```

### 4. Configure xnetd

Install the matching daemon, hook and configuration together. Replace `allowed_users` with a `[users]` table. Each account may join only the named networks. An empty list permits cleanup of its own recorded attachments. Missing accounts are skipped.

Keep the previous network grants until older containers stop. To release an older attachment, xnetd checks the owner of its pinned namespace and every saved network.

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
# Unix socket for OCI hooks to communicate with xnetd
socket = "/var/lib/xnetd/sock"
```

For a fresh installation, run `sudo systemctl enable --now xnetd.socket`. For a socket upgrade stop `xnetd.socket` and `xnetd.service` together before replacing the units, then reload systemd and start the socket again.

Rootless Podman mounts a private `/run` before launching Netavark. The supplied socket listens at `/var/lib/xnetd/sock` and provides `/run/xnetd/sock` as a compatibility symlink for OCI hooks.

### 5. Configure Rootless Podman

In `~/.config/containers/containers.conf` (or `/etc/containers/containers.conf`):

```toml
[network]
netavark_plugin_dirs = ["/usr/local/libexec/netavark"]

[engine]
# Point to xnetd's OCI hooks
hooks_dir = ["/etc/containers/oci/hooks.d"]
```

If you already use plugins, append the directory to your existing list. The hook directory is only needed for annotations.

## Host Requirements

- **podman** (v4.0+): Container runtime
- **netavark** (v1.0+): Network driver with bridge support
- **aardvark-dns** (v1.0+): Embedded DNS
- The OCI hook uses `/usr/bin/nsenter` and `/usr/bin/tee`.
- **xnetd**: This daemon

The supplied system service runs xnetd as root on the bridge host. Run each workload with rootless Podman under its own service account.

## Netavark driver usage

As an allowed user, create a local network that refers to a host bridge. The host administrator creates `mynet` first.

```bash
podman network create --driver netavark-xnetd --opt rootful_network=mynet shared
podman run --network shared --name app myimage:latest
```

For static addresses, use `--network shared:ip=10.0.0.42,ip6=fd00::42`. Set subnets, DNS and routing on the host bridge. Do not add the hook annotations to a driver-managed container.

The driver supports one attachment per host bridge and namespace. It requires the standard Podman runtime layout under `/run/user/<uid>/netns`. Published ports and extra per-container driver options are unsupported. Test coverage uses Podman 5.8 and Netavark 1.17.

## OCI hook usage

Once installed and configured, simply attach annotations to your containers:

```bash
podman run --network none \
  --annotation org.octanix.rootful_networks=mynet \
  --annotation org.octanix.container_name=app.local \
  --annotation org.octanix.static_ip.mynet=10.0.0.42 \
  myimage:latest
```

The xnetd daemon handles the rest. Logs appear in journalctl:

```bash
journalctl -u xnetd -f
```

## Development

Clone the repo and build:

```bash
git clone https://github.com/jamesbraid/podman-xnetd.git
cd podman-xnetd
go build -o xnetd ./cmd/xnetd
go build -o oci-hook ./cmd/oci-hook
go build -o netavark-xnetd ./cmd/netavark-xnetd
```

Run unit tests:

```bash
go test ./...
```

Run integration tests (requires podman + netavark + systemd cgroup):

```bash
docker run --privileged --cgroupns=host \
  -v /sys/fs/cgroup:/sys/fs/cgroup \
  -v "$PWD/out:/out:ro" \
  xnetd-harness:local
```

See `test/harness/` for the test setup.
