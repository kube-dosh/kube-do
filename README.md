# kube-do

**English** | [简体中文](README.zh-CN.md)

[![Release](https://github.com/kube-dosh/kube-do/actions/workflows/release.yml/badge.svg)](https://github.com/kube-dosh/kube-do/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/kube-dosh/kube-do?include_prereleases)](https://github.com/kube-dosh/kube-do/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/kube-dosh/kube-do)](go.mod)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
![Target platform](https://img.shields.io/badge/platform-linux-lightgrey)

> Reproducible, air-gapped Kubernetes installation and lifecycle management for controlled networks.

kube-do is an opinionated Kubernetes installer and lifecycle manager for RHEL-family and Debian-family Linux. It prepares, verifies, versions, and distributes every dependency required to build a highly available Kubernetes cluster, then uses Ansible to configure the hosts and bootstrap the cluster.

The installer host is the only machine that needs upstream network access. Target nodes receive pinned binaries and container images from the installer host and do not require public DNS, internet access, Docker, or upstream operating-system package repositories.

> [!IMPORTANT]
> kube-do is pre-production software. Fresh installation and the complete Debian 13 `amd64` lifecycle have been validated end to end in disposable virtual environments. RHEL-family lifecycle validation and long-running production hardening are still in progress. Evaluate kube-do in a non-critical environment before adopting it for production.

## Contents

- [Project overview](#project-overview)
- [Capabilities](#capabilities)
- [Architecture](#architecture)
- [Supported platforms](#supported-platforms)
- [Requirements](#requirements)
- [Quick start](#quick-start)
- [Configuration](#configuration)
- [Operations guide](#operations-guide)
- [HTTP API](#http-api)
- [Builds and release artifacts](#builds-and-release-artifacts)
- [Security model](#security-model)
- [Validation status](#validation-status)
- [Troubleshooting](#troubleshooting)
- [Development](#development)
- [Documentation](#documentation)
- [Contributing](#contributing)
- [License](#license)

## Project overview

kube-do is designed for isolated data centers, regulated environments, edge sites, and lab platforms where repeatability and explicit dependency control matter more than access to the latest upstream packages.

The project separates the installation workflow into two layers:

- **Resource layer:** the `kube-do` CLI downloads and validates artifacts, mirrors digest-pinned images, deploys or reuses a private OCI registry, serves binaries over HTTP, and renders Ansible configuration.
- **Cluster layer:** Ansible prepares hosts, installs containerd, configures the control-plane VIP and API load balancer, runs `kubeadm`, installs Cilium, and verifies the cluster.

This separation makes the resource set reviewable before any target host is modified. A **Build** groups Kubernetes, binaries, Helm charts, and container images into one immutable resource version. Operators maintain a single `cluster.yaml`; kube-do generates the Ansible inventory and variables from it.

### Design principles

- **Offline by design.** Target nodes consume verified artifacts only from the installer host.
- **Pinned and reproducible.** Builds pin versions, checksums, image digests, and platform-specific artifacts.
- **One configuration source.** `cluster.yaml` is the user-facing source of truth.
- **Explicit destructive operations.** Lifecycle operations that can lose data require confirmation and create pre-change snapshots where applicable.
- **Operational reuse.** The same implementation powers `kube-do` CLI commands and the asynchronous daemon API.

## Capabilities

| Capability | Description |
| --- | --- |
| Air-gapped install | Prepare a private registry, mirror images, serve verified binaries, and install without target-node internet access. |
| Highly available control plane | kubeadm control plane with keepalived VIP and HAProxy API endpoint managed by systemd and containerd. |
| Worker scale-out | Add workers through the CLI or API and persist the updated cluster definition only after success. |
| Control-plane scale-out | Join new control-plane nodes, verify etcd membership, and roll HAProxy/keepalived configuration one node at a time. |
| Node removal | Drain, remove the Node and etcd member where applicable, reset the host, and roll the HA configuration. |
| In-place upgrade | Upgrade control planes and workers one node at a time with a pre-upgrade etcd snapshot and rollback archive. |
| Upgrade rollback | Restore the previous Build configuration and pre-upgrade etcd snapshot. |
| etcd backup and restore | Create validated snapshots and restore every etcd member with safety backups and post-restore add-on reconciliation. |
| Certificate inspection | Check certificate expiration across control-plane nodes and return structured results. |
| Cluster uninstall | Reset Kubernetes state on every node while preserving registry data, artifacts, and snapshots. |
| CLI and HTTP API | Run operations interactively or through persisted asynchronous jobs with logs, status, results, and cancellation. |

## Architecture

```mermaid
flowchart LR
    subgraph Installer["Installer Host (may access upstream sources)"]
        CLI["kube-do CLI / daemon"]
        CACHE["Artifact cache"]
        DOWNLOAD["Download Server :8080"]
        REGISTRY["Private Registry :5000"]
    end

    subgraph Cluster["Target network (no internet access required)"]
        CP["Control-plane nodes"]
        VIP["VIP + HAProxy + keepalived"]
        WORKERS["Worker nodes"]
    end

    CLI --> CACHE
    CACHE --> DOWNLOAD
    CACHE --> REGISTRY
    DOWNLOAD -->|"verified binaries"| CP
    DOWNLOAD -->|"verified binaries"| WORKERS
    REGISTRY -->|"HTTPS images"| CP
    REGISTRY -->|"HTTPS images"| WORKERS
    VIP --> CP
    WORKERS --> VIP
```

### Resource layer

The installer host prepares the following resources:

- Platform-specific kubeadm, kubelet, kubectl, containerd, runc, CNI plugins, crictl, Helm, and Cilium CLI binaries.
- Kubernetes, Cilium, CoreDNS, and supporting container images.
- Digest-pinned HAProxy and keepalived runtime images, or legacy local-build fallback images.
- A private registry backed by the digest-pinned crproxy container image from GHCR, protected by a self-signed or operator-provided TLS certificate.
- Rendered Ansible inventory and group variables for the target cluster.

Every downloaded binary is checked against the SHA-256 value recorded in the Resource Manifest. Image digests are verified when the Build pins them.

### Cluster layer

The Ansible playbooks perform the following work:

1. Validate the target OS, CPU architecture, storage capacity, and host prerequisites.
2. Disable swap and zram, adjust firewall and SELinux behavior, and load required kernel modules.
3. Install containerd, runc, CNI plugins, crictl, kubeadm, kubelet, and kubectl.
4. Start HAProxy and keepalived containers before Kubernetes exists.
5. Initialize the first control-plane node and join the remaining control-plane nodes and workers.
6. Install Cilium with kube-proxy replacement and verify CoreDNS and Hubble Relay readiness.

The control plane is exposed at `https://<VIP>:<apiPort>`. HAProxy forwards traffic to the local `kube-apiserver`; keepalived manages the VIP.

## Supported platforms

### Target operating systems

| Manifest family | Supported distributions | Notes |
| --- | --- | --- |
| `rhel` | RHEL-family 9, Rocky Linux 9, Fedora 44 | Fedora 44 requires the installer host and all targets to run Fedora 44. |
| `debian` | Debian 12/13, Ubuntu 22.04/24.04 | Debian-family handling covers SELinux, firewall, swap, and package-manager differences. |

Supported CPU architectures are `amd64` (`x86_64`) and `arm64` (`aarch64`). One Build can contain artifacts for both architectures. The installer host must currently use the same architecture as the target cluster because the crproxy image is cached for the installer architecture and the legacy local HA build fallback is a native program.

### Validation status

| Platform | Installation | Full lifecycle |
| --- | --- | --- |
| Rocky Linux 9.8 `amd64` | Validated with three control-plane nodes and one worker. | Pending |
| Debian 12 `amd64` | Validated. | Pending |
| Fedora 44 `amd64` | Validated in disposable libvirt. | Pending |
| Debian 13 `amd64` | Validated in disposable libvirt. | Validated: install, backup, node removal, restore, scale-out, upgrade, rollback, restore, and uninstall. |
| Ubuntu 22.04/24.04 | Supported by code and Ansible paths; E2E pending. | Pending |
| `arm64` targets | Resource and build paths implemented; cluster E2E pending. | Pending |

See [Validation status](#validation-status) for the complete tested scope.

## Requirements

### Installer host

- Linux on the same CPU architecture as the target cluster.
- Root or passwordless sudo for registry deployment, cache preparation, artifact serving, and Ansible execution.
- `podman` on `PATH` for loading and running the pinned crproxy image that backs the private registry.
- Outbound network access to upstream artifact and image sources when preparing a Build.
- `ansible-playbook` available on `PATH` when running installation or lifecycle playbooks.
- SSH access to every control-plane and worker node. Key-based authentication is recommended.
- Synchronized clocks across the installer host and all target nodes. kube-do does not configure NTP.
- No C toolchain is required for the default digest-pinned HA image path. The legacy local-build fallback requires `gcc`, `make`, `pkg-config`, and OpenSSL development headers (`openssl-devel` on RHEL-family systems, `libssl-dev` on Debian-family systems).
- When using the local HA build fallback, the installer host C library must not be newer than the target node libraries. Prebuilt HA images do not inherit the installer host ABI.

When installing kube-do from source, Go 1.27 is required. Release binaries are statically linked with `CGO_ENABLED=0` and do not require Go on the installer host.

### Target nodes

- A supported distribution matching `platform.osFamily` in `cluster.yaml`.
- Root SSH access and Python 3 for Ansible. Debian and Ubuntu targets must already have Python 3 installed.
- At least 20 GiB total and 5 GiB free on the root filesystem. At least 50 GiB is recommended for control-plane nodes; low-latency storage is strongly recommended for etcd.
- A recommended starting point is 4 vCPU, 8 GiB RAM, and 100 GiB SSD for control-plane nodes, and 2 vCPU, 4 GiB RAM, and 50 GiB disk for workers. Size worker nodes for the intended workload.
- Network access to the installer host on TCP `8080` and `5000`.
- Network access to `<VIP>:<apiPort>` from every node, local TCP `6443` on control-plane nodes, and VRRP protocol `112` between control-plane nodes.
- Standard system utilities including `ip`, `pgrep`, `mount`, `cp`, `modprobe`, `sysctl`, `swapoff`, `sha256sum`, `tar`, `gzip`, and `systemctl`. RHEL-family targets also require `getenforce` and `setenforce`.

> [!IMPORTANT]
> kube-do takes ownership of host configuration. Installation disables swap and zram, disables firewalld or ufw, and disables SELinux on RHEL-family targets. Use dedicated nodes and review these behaviors before running the installer in an existing environment.

Target nodes do not require public internet access or a working upstream DNS resolver. If `/etc/resolv.conf` is missing, the prerequisites role creates a placeholder and derives cluster DNS forwarding from any available non-loopback resolver.

### Network ports

| Source | Destination | Port | Purpose |
| --- | --- | --- | --- |
| Target nodes | Installer host | TCP `8080` | Download verified binaries and checksums. |
| Target nodes | Installer host | TCP `5000` | Pull container images from the private registry. |
| Installer host | Target nodes | TCP `22` by default | Ansible over SSH. |
| Cluster clients | Control-plane VIP | TCP `16443` by default | Kubernetes API through HAProxy. |
| Control-plane nodes | Local node | TCP `6443` | Local kube-apiserver. |
| Control-plane nodes | Control-plane peers | VRRP `112` | keepalived VIP election. |

## Quick start

The commands below assume that `cluster.yaml` has been prepared for your environment and that `kube-do` is run from the repository root or installed on `PATH`.

### 1. Install the CLI

Download a release archive from [GitHub Releases](https://github.com/kube-dosh/kube-do/releases), or build from source:

```bash
git clone https://github.com/kube-dosh/kube-do.git
cd kube-do
CGO_ENABLED=0 go build -trimpath -o kube-do ./cmd/kube-do
sudo install -m 0755 kube-do /usr/local/bin/kube-do
kube-do version
```

### 2. Create and validate the cluster configuration

```bash
cp examples/cluster.yaml cluster.yaml
$EDITOR cluster.yaml
kube-do check --config cluster.yaml
```

`check` validates the configuration and the embedded Resource Manifest. Before artifacts are downloaded it reports them as missing, but it still verifies that the selected Build, platform, and configuration are internally consistent.

### 3. Download node binaries and prepare HA inputs

```bash
sudo kube-do download \
  --config cluster.yaml \
  --binaries-only \
  --cache-dir /var/cache/kube-do
```

This step downloads the target-platform binaries and caches the crproxy container image pinned in `spec.registry.image` as a Podman-loadable archive. Only the installer host needs GHCR access; target nodes never pull directly from GHCR. If the Build uses prebuilt HA images with `source` and `digest`, HAProxy and keepalived are not compiled locally and their unused fallback binaries are skipped.

### 4. Deploy or reuse the private registry

```bash
sudo kube-do registry \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do
```

If the configured registry already responds over HTTPS, kube-do reuses it. Otherwise it loads the cached crproxy image with Podman, generates a private CA and server certificate, renders `/etc/kube-do/registry/crproxy.yaml`, and starts `kube-do-registry.service`. The container uses host networking, a read-only root filesystem, no capabilities, and a persistent data directory from `registry.dataDir`. The crproxy management console and admin API share port `5000`; its administrator password is generated once at `/etc/kube-do/registry/crproxy.env` with mode `0600`. Use `--dry-run --output-dir registry-bundle` to inspect the generated bundle without modifying the host.

### 5. Mirror container images

```bash
sudo kube-do download \
  --config cluster.yaml \
  --images-only \
  --cache-dir /var/cache/kube-do
```

Node images are copied directly between registries without being written to local disk, preserving multi-architecture manifest indexes. Prebuilt HAProxy and keepalived images are verified against their pinned digests before and after mirroring.

### 6. Serve artifacts and install the cluster

Keep the Download Server running in a separate terminal:

```bash
sudo kube-do serve --dir /var/cache/kube-do --addr :8080
```

Validate the registry and start the installation:

```bash
sudo kube-do check \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do \
  --registry

sudo kube-do install --config cluster.yaml
```

Useful installation options:

```bash
sudo kube-do install --config cluster.yaml --check       # Ansible check mode
sudo kube-do install --config cluster.yaml -v            # Increase Ansible verbosity
sudo kube-do install --config cluster.yaml --tags ha     # Run selected tags only
sudo kube-do install --config cluster.yaml --limit cp-1  # Limit the target hosts
sudo kube-do install --config cluster.yaml --skip-render # Reuse the rendered inventory
```

The Download Server must remain available until installation finishes. It uses plain HTTP without authentication and should be exposed only on a controlled management network.

### 7. Verify the cluster

Run the following on a control-plane node or with a kubeconfig copied from one:

```bash
sudo kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes -o wide
sudo kubectl --kubeconfig /etc/kubernetes/admin.conf get pods -A
```

## Configuration

The complete example is available at [examples/cluster.yaml](examples/cluster.yaml). Configuration is decoded with strict field checking: unknown or misspelled fields are rejected.

```yaml
apiVersion: kube-do.io/v1alpha1
kind: ClusterConfig
metadata:
  name: demo

build: v1.36.5-kube-do.1

platform:
  osFamily: rhel   # rhel | debian
  arch: amd64      # amd64 | arm64

installer:
  address: 10.0.0.10
  downloadPort: 8080

registry:
  address: 10.0.0.10:5000
  dataDir: /var/lib/kube-do/registry
  tls:
    mode: selfSigned

ssh:
  user: root
  port: 22
  # privateKeyFile: /root/.ssh/kube-do

controlPlane:
  vip: 10.0.0.100
  apiPort: 16443
  vrrp:
    routerId: 51
    password: kube-do
  nodes:
    - name: cp-1
      address: 10.0.0.11
    - name: cp-2
      address: 10.0.0.12
    - name: cp-3
      address: 10.0.0.13

workers:
  - name: worker-1
    address: 10.0.0.21
  - name: worker-2
    address: 10.0.0.22

cni:
  name: cilium
  kubeProxyReplacement: true
  podCIDR: 10.244.0.0/16
  serviceCIDR: 10.96.0.0/12
  clusterDomain: cluster.local
```

### Defaults

| Field | Default | Description |
| --- | --- | --- |
| `platform.osFamily` | `rhel` | `rhel` or `debian`. |
| `platform.arch` | `amd64` | `amd64` or `arm64`; must match the manifest, target nodes, and installer host. |
| `installer.downloadPort` | `8080` | Download Server port. |
| `ssh.user` | `root` | Ansible SSH user. |
| `ssh.port` | `22` | Ansible SSH port. |
| `registry.dataDir` | `/var/lib/kube-do/registry` | Absolute host path for registry data; mounted at `/var/lib/crproxy` in the crproxy container. |
| `registry.tls.mode` | `selfSigned` | `selfSigned` or `provided`. |
| `controlPlane.apiPort` | `16443` | HAProxy API endpoint; must not be `6443`. |
| `controlPlane.vrrp.routerId` | `51` | VRRP router ID, 1-255. |
| `controlPlane.vrrp.password` | `kube-do` | VRRPv2 password, 1-8 characters: letters, digits, `.`, `_`, or `-`. |
| `cni.name` | `cilium` | Currently the only supported CNI. |
| `cni.kubeProxyReplacement` | `true` | Must currently be enabled. |
| `cni.podCIDR` | `10.244.0.0/16` | Pod network. |
| `cni.serviceCIDR` | `10.96.0.0/12` | Service network. |
| `cni.clusterDomain` | `cluster.local` | Cluster DNS domain. |

`controlPlane.apiPort` cannot be `6443` because kube-apiserver already listens on that port on every control-plane node. The control-plane endpoint is rendered as `https://<VIP>:<apiPort>`.

### Validation rules

- Cluster names, node names, and DNS names must be valid lowercase DNS names.
- Node addresses and the VIP must be IPv4; names and addresses must be unique.
- `installer.address` must be a hostname or IP without a scheme or port; `registry.address` must be `host:port`.
- `registry.dataDir` and paths in `provided` TLS mode must be absolute.
- Pod and service networks must be valid, non-overlapping IPv4 networks and must not contain node addresses or the control-plane VIP.
- `build` must be a safe single path segment.
- The selected platform must exist in the Resource Manifest.
- `cluster.yaml` and every Resource Manifest must contain exactly one YAML document.

### Registry TLS

- **`selfSigned`** generates an ECDSA P-256 CA, server certificate, and private key. The trust anchor is fixed at `/etc/kube-do/registry/tls/ca.crt`, and target nodes trust it through containerd `hosts.toml`. This mode rejects external TLS files.
- **`provided`** reuses an existing certificate chain and requires absolute paths for `caFile`, `certFile`, and `keyFile`. The CLI also uses this CA when probing the registry.

When reusing a self-signed certificate, kube-do checks the SAN, validity period, certificate chain, and private-key consistency. The certificate is regenerated when the registry address changes or the certificate is invalid.

crproxy runs as a container with its TLS files and configuration bind-mounted read-only. Registry actions are intentionally anonymous (`pull`, `push`, `delete`, and `catalog`) so existing containerd clients keep working without credentials. The management console and admin API are protected by the generated administrator password and share port `5000`; deploy the registry only on a trusted management network.

## Operations guide

### Preflight checks

Run configuration, cache, and registry checks before any lifecycle operation:

```bash
kube-do check \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do \
  --registry
```

Use `--strict` to treat warnings as failures.

### Add workers

Add one or more workers through the CLI:

```bash
kube-do node add \
  --config cluster.yaml \
  --role worker \
  --node worker-3=10.0.0.23 \
  --node worker-4=10.0.0.24
```

The operation generates a join command, prepares the new nodes, joins them, waits for readiness, and only then writes the updated definition back to `cluster.yaml`. Use `--skip-config` if an external system owns the configuration file.

### Add control-plane nodes

```bash
kube-do node add \
  --config cluster.yaml \
  --role control-plane \
  --node cp-4=10.0.0.14
```

kube-do creates a pre-change etcd snapshot, uploads a fresh control-plane certificate key, joins the node, verifies etcd membership, and rolls HAProxy/keepalived configuration across the control-plane nodes.

### Upgrade Kubernetes in place

Validate the upgrade path first:

```bash
kube-do upgrade plan \
  --config cluster.yaml \
  --to-build v1.36.6-kube-do.1
```

Apply the upgrade:

```bash
kube-do upgrade apply \
  --config cluster.yaml \
  --to-build v1.36.6-kube-do.1
```

Upgrades accept patch releases or a single minor-version step. Downgrades and skips across multiple minor versions are rejected. kube-do prepares the target artifacts, creates a pre-upgrade etcd snapshot, archives the old control-plane configuration, upgrades control planes and workers one node at a time, and refreshes Cilium and verification.

### Roll back an upgrade

```bash
kube-do upgrade rollback \
  --config cluster.yaml \
  --to-build v1.36.5-kube-do.1 \
  --snapshot ./etcd-backups/demo-etcd-20261120T120000Z.db \
  --yes
```

Rollback restores the previous Build configuration and etcd snapshot. It is a state rollback, not a `kubeadm` downgrade, and it cannot preserve writes made after the selected snapshot.

### Back up etcd

```bash
kube-do etcd backup \
  --config cluster.yaml \
  --backup-dir ./etcd-backups \
  --retain 10
```

The snapshot is created on the first control-plane node, validated with `etcdutl snapshot status`, downloaded to the installer host, and checked again for size and SHA-256.

### Restore etcd

```bash
kube-do etcd restore \
  --config cluster.yaml \
  --snapshot ./etcd-backups/demo-etcd-20261120T120000Z.db \
  --yes
```

The restore creates a safety snapshot, restores every etcd member, starts the primary control plane first, rebuilds static control-plane containers and kubelet authorization state, reconciles Cilium, CoreDNS, and Hubble Relay, and waits for nodes and etcd health.

### Check certificates

```bash
kube-do certs check --config cluster.yaml --json
```

Certificates expiring within 90 days are warnings by default; certificates expiring within 30 days are critical.

### Remove a node

```bash
kube-do node remove \
  --config cluster.yaml \
  --name worker-2 \
  --role worker \
  --yes
```

Removing a control-plane node also removes its etcd member and rolls the HA configuration on the surviving nodes. The last control-plane node cannot be removed.

### Uninstall the cluster

```bash
kube-do cluster uninstall \
  --config cluster.yaml \
  --yes
```

Uninstall stops kubelet and HA containers, runs `kubeadm reset`, and removes Kubernetes state from every node. Registry data, artifact cache, and etcd snapshots are preserved by default. Add `--delete-config` to remove `cluster.yaml` after a successful uninstall.

## HTTP API

`kube-do daemon` exposes asynchronous lifecycle operations for automation and platform integration.

```bash
sudo kube-do daemon \
  --addr 127.0.0.1:8090 \
  --artifact-addr :8080 \
  --cache-dir /var/cache/kube-do \
  --data-dir /var/lib/kube-do/daemon \
  --ansible-dir /opt/kube-do/ansible \
  --api-token "$KUBE_DO_API_TOKEN"
```

Core endpoints:

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/healthz` | Liveness check. |
| `GET` | `/api/v1/clusters` | List registered clusters. |
| `POST` | `/api/v1/clusters` | Register a `ClusterConfig`. |
| `GET` | `/api/v1/clusters/{name}` | Read cluster details. |
| `POST` | `/api/v1/clusters/{name}/install` | Start an asynchronous installation. |
| `POST` | `/api/v1/clusters/{name}/nodes` | Add workers or control-plane nodes. |
| `DELETE` | `/api/v1/clusters/{name}/nodes/{node}?confirm=true` | Remove a node. |
| `POST` | `/api/v1/clusters/{name}/upgrade` | Start an in-place upgrade. |
| `POST` | `/api/v1/clusters/{name}/upgrade/rollback` | Roll back an upgrade. |
| `POST` | `/api/v1/clusters/{name}/etcd-backups` | Create an etcd snapshot. |
| `POST` | `/api/v1/clusters/{name}/etcd-restores` | Restore an etcd snapshot. |
| `POST` | `/api/v1/clusters/{name}/certs/check` | Check certificate expiration. |
| `POST` | `/api/v1/clusters/{name}/uninstall` | Uninstall the cluster. |
| `GET` | `/api/v1/jobs` | List jobs, optionally filtered by cluster. |
| `GET` | `/api/v1/jobs/{id}` | Read job status and result. |
| `GET` | `/api/v1/jobs/{id}/logs` | Read job logs. |
| `POST` | `/api/v1/jobs/{id}/cancel` | Request cancellation. |

The API binds to loopback by default. When exposing it to a management network, enable the bearer token and place the daemon behind a TLS-terminating reverse proxy or network access control. See [docs/api.md](docs/api.md) for request bodies and complete examples.

## Builds and release artifacts

### Builds versus releases

- A **Build** is an immutable resource set, such as `v1.36.6-kube-do.1`. It pins Kubernetes, binaries, charts, and images.
- A **Release** is a version of the `kube-do` CLI and its release archives.

Updating the CLI does not automatically change a Build, and creating a Build does not necessarily require a new CLI release.

The repository currently bundles these example Builds:

- `v1.36.5-kube-do.1`
- `v1.36.6-kube-do.1`

### Create a new Build

```bash
go run ./cmd/kube-do manifest bump \
  --kubernetes v1.36.6 \
  --build v1.36.6-kube-do.1 \
  --out manifests/builds/v1.36.6-kube-do.1.yaml
```

Review the generated manifest before committing it. Change only the component versions that you intend to advance; kube-do resolves dependent kubeadm and Cilium image versions and recomputes checksums for changed binaries.

### CLI release assets

The [Release workflow](.github/workflows/release.yml) runs when a GitHub Release is published. It checks formatting, runs `go vet`, executes the race-enabled test suite, and builds static Linux binaries for `amd64` and `arm64` with version, commit, and build time injected through linker flags.

Assets are named as follows:

```text
kube-do_<release-tag>_linux_amd64.tar.gz
kube-do_<release-tag>_linux_arm64.tar.gz
checksums.txt
```

Verify downloaded assets before use:

```bash
sha256sum -c checksums.txt
```

## Security model

kube-do is intended for controlled, isolated environments. Before using it, review the following operational characteristics:

- The Download Server uses plain HTTP without authentication.
- The daemon API binds to loopback by default and should use a bearer token when exposed to a management network.
- The private registry uses TLS. Registry actions remain anonymous for containerd compatibility; the crproxy management console and admin API are protected by a generated administrator password in `/etc/kube-do/registry/crproxy.env`.
- HAProxy and keepalived use `hostNetwork`; keepalived also uses `hostPID` and additional network capabilities.
- RHEL-family target nodes have SELinux disabled by design.
- Swap, zram, firewalld, and ufw are disabled on target nodes.
- Prebuilt HAProxy and keepalived images carry a fixed AlmaLinux 9 runtime baseline. The legacy local-build fallback inherits runtime libraries from the installer host and requires an ABI-compatible environment.

Recommended controls:

- Use a dedicated management network and restrict access to ports `8080` and `5000`, including the crproxy management console.
- Never expose the installer host or daemon directly to untrusted networks.
- Keep `cluster.yaml`, SSH private keys, registry credentials, and etcd snapshots on protected storage.
- Restrict access to the daemon with a bearer token, TLS termination, and network policy.
- Protect etcd snapshots as sensitive data; they contain cluster state.
- Validate Build manifests, release checksums, and image digests before use.

## Validation status

The project has been tested in isolated libvirt/QEMU environments using blank RHEL-family and Debian-family cloud images. Target nodes had no public internet access during installation.

Validated scenarios include:

- Fresh Rocky Linux 9.8, Debian 12, Fedora 44, and Debian 13 `amd64` installations with three control-plane nodes and one worker.
- Containerized HAProxy and keepalived, including VIP failover and node reboot recovery.
- Cilium kube-proxy replacement, CoreDNS, and Hubble Relay readiness.
- Digest-pinned HAProxy and keepalived image mirroring and startup without local HA compilation.
- Daemon API authentication, cluster registration, conflict handling, etcd backup validation, structured certificate checks, task cancellation, and job history recovery after daemon restart.
- Debian 13 `amd64` full lifecycle: install, backup, API-driven worker removal, etcd restore, control-plane scale-out, in-place upgrade, rollback, second restore, and API-driven uninstall.

Still unvalidated:

- Physical RHEL 9 hardware, non-default MTUs, complex switch topologies, and production network behavior.
- Ubuntu 22.04/24.04 and `arm64` end-to-end installation.
- Arbitrary installer/target glibc ABI combinations.
- Long-running stability, abrupt power-loss recovery, and every interrupted-installation recovery path.
- Full lifecycle drills on RHEL-family distributions. Current multi-node lifecycle validation is limited to Debian 13 `amd64`.

The automated tests cover configuration parsing, manifest validation, archive extraction safety, downloads, registry handling, rendering, installation command construction, job lifecycle and persistence, certificate output parsing, and backup metadata validation. The real API harness is documented in [docs/e2e.md](docs/e2e.md).

## Troubleshooting

### `check` reports missing artifacts

This is expected before the first download. Run `kube-do download --binaries-only` and `kube-do download --images-only` with the same `--cache-dir` used by later commands.

### Registry probe fails

- Confirm the registry is listening on the address in `cluster.yaml`.
- Verify `registry.tls.mode` and the configured CA.
- Check that target nodes can reach TCP `5000`.
- If reusing an existing registry, confirm the certificate SAN includes the configured registry hostname or IP.
- Inspect the service with `systemctl status kube-do-registry` and `journalctl -u kube-do-registry`.

### Registry image is missing

`kube-do check` reports a `registry-image` warning when the cached crproxy archive is absent. Run `kube-do download --binaries-only` with the same `--cache-dir`, and make sure `spec.registry.image` in the Build is pinned to an immutable `sha256` digest.

### Installation cannot fetch binaries

- Confirm `kube-do serve` is running for the entire installation.
- Confirm `installer.address` and `installer.downloadPort` point to the served endpoint.
- Check routing and firewall rules from a target node to TCP `8080`.
- Confirm the artifact cache contains the selected Build and platform.

### Nodes do not join

- Verify SSH connectivity and Python 3 on the target nodes.
- Confirm clocks are synchronized across the installer host and target nodes.
- Confirm VRRP traffic and control-plane API routing are allowed.
- Check for stale Node objects or an incomplete previous `kubeadm join`; kube-do attempts to reset incomplete joins before retrying.
- Read daemon job logs or rerun the CLI command with `-v`.

### Upgrade or restore fails

- Do not start a second lifecycle operation; the daemon rejects concurrent jobs for the same cluster.
- Inspect the job logs and the Ansible output in the job work directory.
- Check node readiness, etcd endpoint health, and control-plane static pod status.
- If a rollback or restore is required, use a snapshot created before the failed operation. Writes made after the selected snapshot are not preserved.

### Daemon job was interrupted

If the daemon stopped while a job was running, the job is marked `interrupted` and is not resumed automatically. Inspect the remote state before retrying. Idempotent operations can usually be rerun after confirming that no Ansible process is still active.

## Development

Prerequisites: Go 1.27. The native HA build dependencies are needed only for the local-build fallback. Ansible is required only when running installation or lifecycle playbooks.

```bash
CGO_ENABLED=0 go build -trimpath -o kube-do ./cmd/kube-do
gofmt -l ./cmd ./internal ./manifests
go vet ./...
go test ./...
go test -race ./...
```

Generate the Ansible inventory and run a syntax check:

```bash
kube-do render --config cluster.yaml --out rendered
cd ansible
ansible-playbook -i ../rendered/inventory.ini --syntax-check site.yml
```

Run the real daemon API E2E against an existing cluster with:

```bash
KUBE_DO_E2E_CONFIG=/path/to/cluster.yaml hack/e2e-daemon.sh
```

### Repository layout

```text
kube-do/
├── cmd/kube-do/            # CLI entry point
├── internal/               # download, registry, manifest, render, install, ops, and verification logic
├── manifests/builds/       # one Resource Manifest per Build
├── examples/cluster.yaml   # example user configuration
├── ansible/                # playbooks, roles, and templates
├── docs/adr/               # architecture decision records
├── docs/api.md             # HTTP API reference
├── docs/e2e.md             # daemon API E2E harness
├── .github/workflows/      # release and HA image automation
├── GLOSSARY.md
├── LICENSE
├── NOTICE
├── README.md
└── README.zh-CN.md
```

Generated directories such as `rendered/`, `dist/`, `registry-bundle*/`, and local `cluster*.yaml` files are ignored by Git.

## Documentation

- [Glossary](GLOSSARY.md)
- [HTTP API reference](docs/api.md)
- [daemon API E2E](docs/e2e.md)
- [Architecture decision records](docs/adr)
- [Example cluster configuration](examples/cluster.yaml)
- [Release workflow](.github/workflows/release.yml)
- [Chinese README](README.zh-CN.md)

Key architecture decisions:

- [ADR-0001: Resource layer versus cluster layer](docs/adr/0001-kube-do-resource-layer-ansible-cluster-layer.md)
- [ADR-0002: SELinux disabled on target nodes](docs/adr/0002-selinux-disabled-on-target-nodes.md)
- [ADR-0003: First Build baseline](docs/adr/0003-first-build-baseline-k8s-1.36-cilium-1.20.md)
- [ADR-0004: CNCF Distribution instead of Harbor (superseded by ADR-0009)](docs/adr/0004-registry-is-distribution-not-harbor.md)
- [ADR-0005: Installer host ABI compatibility](docs/adr/0005-installer-host-build-abi.md)
- [ADR-0006: Multi-platform manifests](docs/adr/0006-multi-platform-manifest-and-debian-arm64.md)
- [ADR-0007: Containerized HAProxy and keepalived](docs/adr/0007-keepalived-runs-as-containerd-container.md)
- [ADR-0008: Prebuilt HA runtime images](docs/adr/0008-prebuilt-ha-runtime-images.md)
- [ADR-0009: crproxy as the default registry](docs/adr/0009-crproxy-as-default-registry.md)

## Contributing

Contributions are welcome through issues and pull requests in the [kube-dosh/kube-do repository](https://github.com/kube-dosh/kube-do).

Please include:

- A clear description of the problem and expected behavior.
- Reproduction steps or test coverage where possible.
- Validation results for changes that affect installation, host configuration, or artifact handling.
- Updates to the glossary or ADRs when terminology or architectural behavior changes.

Before submitting a pull request, run formatting, vet, and tests with the commands in [Development](#development).

## License

kube-do is licensed under the [Apache License, Version 2.0](LICENSE). You may use, modify, and distribute it under the terms of that license. The patent grant in Apache-2.0 applies to contributors' patent claims that are necessarily infringed by their contributions.

Copyright 2026 The kube-do Authors. See [NOTICE](NOTICE) for attribution information.
