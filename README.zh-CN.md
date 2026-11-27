# kube-do

[English](README.md) | **简体中文**

[![Release](https://github.com/kube-dosh/kube-do/actions/workflows/release.yml/badge.svg)](https://github.com/kube-dosh/kube-do/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/kube-dosh/kube-do?include_prereleases)](https://github.com/kube-dosh/kube-do/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/kube-dosh/kube-do)](go.mod)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
![Target platform](https://img.shields.io/badge/platform-linux-lightgrey)

> 面向受控网络环境，提供可复现的离线 Kubernetes 安装与生命周期管理能力。

kube-do 是一个面向 RHEL 系与 Debian 系 Linux 的 Kubernetes 安装器和生命周期管理器。它负责准备、校验、版本化和分发构建高可用 Kubernetes 集群所需的全部依赖，再通过 Ansible 完成主机配置与集群引导。

只有安装机需要访问上游网络。目标节点从安装机获取固定版本的二进制和容器镜像，不需要公网 DNS、互联网访问、Docker 或上游操作系统软件仓库。

> [!IMPORTANT]
> kube-do 仍处于预生产阶段。全新安装以及 Debian 13 `amd64` 的完整生命周期已在一次性虚拟环境中完成端到端验证；RHEL 系生命周期验证和长期生产加固仍在推进。正式用于生产前，请先在非关键环境中充分评估。

## 目录

- [项目介绍](#项目介绍)
- [核心能力](#核心能力)
- [架构](#架构)
- [支持平台](#支持平台)
- [环境要求](#环境要求)
- [快速开始](#快速开始)
- [配置](#配置)
- [运维指南](#运维指南)
- [HTTP API](#http-api)
- [Build 与发布产物](#build-与发布产物)
- [安全模型](#安全模型)
- [验证状态](#验证状态)
- [故障排查](#故障排查)
- [开发](#开发)
- [文档](#文档)
- [贡献](#贡献)
- [许可证](#许可证)

## 项目介绍

kube-do 面向隔离数据中心、合规环境、边缘站点和实验平台。在这些场景中，可重复性和依赖可控性通常比访问最新上游软件包更重要。

项目将安装流程分为两层：

- **资源层：** `kube-do` CLI 下载并校验资源，搬运固定 digest 的镜像，部署或复用私有 OCI Registry，通过 HTTP 提供二进制下载，并渲染 Ansible 配置。
- **集群层：** Ansible 准备主机、安装 containerd、配置控制平面 VIP 与 API 负载均衡、执行 `kubeadm`、安装 Cilium，并验证集群状态。

这种分层使运维人员可以在修改任何目标主机之前审查完整的资源集合。一个 **Build** 将 Kubernetes、二进制、Helm Chart 和容器镜像固定为同一个不可变资源版本。用户只维护一份 `cluster.yaml`，kube-do 根据它生成 Ansible Inventory 与变量。

### 设计原则

- **离线优先。** 目标节点只消费来自安装机的已校验资源。
- **固定且可复现。** Build 固定版本、校验和、镜像 digest 和平台相关产物。
- **单一配置源。** `cluster.yaml` 是用户侧唯一事实来源。
- **破坏性操作显式确认。** 可能丢失数据的生命周期操作必须显式确认，并在适用时创建变更前快照。
- **运维能力复用。** CLI 与异步 daemon API 使用同一套资源、渲染和 Ansible 实现。

## 核心能力

| 能力 | 说明 |
| --- | --- |
| 离线安装 | 准备私有 Registry、搬运镜像、提供已校验二进制，并让目标节点无需公网即可完成安装。 |
| 高可用控制平面 | 使用 kubeadm 控制平面、keepalived VIP 和 HAProxy API 入口，由 systemd 与 containerd 托管。 |
| Worker 扩容 | 通过 CLI 或 API 新增 Worker，仅在成功后写回集群配置。 |
| 控制平面扩容 | 加入新控制平面、校验 etcd 成员，并逐节点滚动 HAProxy/keepalived 配置。 |
| 节点移除 | 驱逐节点、删除 Node 对象和对应 etcd 成员、重置主机，并刷新 HA 配置。 |
| 原地升级 | 创建升级前 etcd 快照与回滚归档，逐节点升级控制平面和 Worker。 |
| 升级回滚 | 恢复旧 Build 配置和升级前 etcd 快照。 |
| etcd 备份与恢复 | 创建并校验快照，使用安全快照恢复所有 etcd 成员，并重建恢复后的集群附加组件。 |
| 证书检查 | 检查所有控制平面节点的证书有效期并返回结构化结果。 |
| 集群卸载 | 重置所有节点上的 Kubernetes 状态，同时保留 Registry 数据、资源缓存和快照。 |
| CLI 与 HTTP API | 支持交互式 CLI，也支持带状态、日志、结果和取消能力的持久化异步任务 API。 |

## 架构

```mermaid
flowchart LR
    subgraph Installer["安装机（可访问上游资源）"]
        CLI["kube-do CLI / daemon"]
        CACHE["资源缓存"]
        DOWNLOAD["Download Server :8080"]
        REGISTRY["私有 Registry :5000"]
    end

    subgraph Cluster["目标网络（无需互联网访问）"]
        CP["控制平面节点"]
        VIP["VIP + HAProxy + keepalived"]
        WORKERS["Worker 节点"]
    end

    CLI --> CACHE
    CACHE --> DOWNLOAD
    CACHE --> REGISTRY
    DOWNLOAD -->|"已校验二进制"| CP
    DOWNLOAD -->|"已校验二进制"| WORKERS
    REGISTRY -->|"HTTPS 镜像"| CP
    REGISTRY -->|"HTTPS 镜像"| WORKERS
    VIP --> CP
    WORKERS --> VIP
```

### 资源层

安装机负责准备以下资源：

- 平台相关的 kubeadm、kubelet、kubectl、containerd、runc、CNI plugins、crictl、Helm 和 Cilium CLI 二进制。
- Kubernetes、Cilium、CoreDNS 及相关容器镜像。
- 固定 digest 的 HAProxy 与 keepalived 运行时镜像，或遗留的本地构建回退镜像。
- 由 GHCR 上固定 digest 的 crproxy 容器镜像支撑、由自签名证书或运维方提供证书保护的私有 Registry。
- 面向目标集群的 Ansible Inventory 与 group variables。

所有下载的二进制都会与 Resource Manifest 中记录的 SHA-256 校验值比对。Build 固定了镜像 digest 时，镜像也会在搬运前后校验 digest。

### 集群层

Ansible Playbook 执行以下工作：

1. 校验目标 OS、CPU 架构、存储容量和主机前置条件。
2. 关闭 Swap 与 zram，调整防火墙和 SELinux 行为，加载所需内核模块。
3. 安装 containerd、runc、CNI plugins、crictl、kubeadm、kubelet 和 kubectl。
4. 在 Kubernetes 集群存在之前启动 HAProxy 与 keepalived 容器。
5. 初始化第一个控制平面，并加入其余控制平面和 Worker。
6. 安装启用 kube-proxy replacement 的 Cilium，并验证 CoreDNS 与 Hubble Relay 就绪。

控制平面通过 `https://<VIP>:<apiPort>` 暴露。HAProxy 将请求转发到本机 `kube-apiserver`，keepalived 负责管理 VIP。

## 支持平台

### 目标操作系统

| Manifest 家族 | 支持的发行版 | 说明 |
| --- | --- | --- |
| `rhel` | RHEL 系 9、Rocky Linux 9、Fedora 44 | Fedora 44 要求安装机和所有目标节点均为 Fedora 44。 |
| `debian` | Debian 12/13、Ubuntu 22.04/24.04 | Debian 家族处理涵盖 SELinux、防火墙、Swap 和包管理器差异。 |

支持的 CPU 架构为 `amd64`（`x86_64`）和 `arm64`（`aarch64`）。一个 Build 可以同时包含两种架构的资源。当前安装机必须与目标集群架构一致，因为 crproxy 镜像按安装机架构缓存，且遗留本地 HA 构建回退是原生程序。

### 验证状态

| 平台 | 全新安装 | 完整生命周期 |
| --- | --- | --- |
| Rocky Linux 9.8 `amd64` | 已使用三控制平面加一 Worker 验证。 | 待验证 |
| Debian 12 `amd64` | 已验证。 | 待验证 |
| Fedora 44 `amd64` | 已在一次性 libvirt 环境验证。 | 待验证 |
| Debian 13 `amd64` | 已在一次性 libvirt 环境验证。 | 已验证：安装、备份、节点移除、恢复、扩容、升级、回滚、再次恢复和卸载。 |
| Ubuntu 22.04/24.04 | 代码与 Ansible 路径已支持；端到端待验证。 | 待验证 |
| `arm64` 目标 | 资源与构建路径已实现；集群端到端待验证。 | 待验证 |

完整验证范围见[验证状态](#验证状态)。

## 环境要求

### 安装机

- Linux，且 CPU 架构与目标集群一致。
- root 或免密 sudo，用于部署 Registry、准备缓存、提供下载服务和执行 Ansible。
- `PATH` 中提供 `podman`，用于加载并运行支撑私有 Registry 的固定 digest crproxy 镜像。
- 准备 Build 时可以访问上游二进制和镜像来源。
- 执行安装或生命周期 Playbook 时，`ansible-playbook` 位于 `PATH` 中。
- 可以 SSH 访问所有控制平面和 Worker 节点，推荐使用密钥认证。
- 安装机与所有目标节点时间同步。kube-do 不负责配置 NTP。
- 默认的固定 digest HA 镜像路径不需要 C 工具链。遗留本地构建回退路径需要 `gcc`、`make`、`pkg-config` 和 OpenSSL 开发头文件；RHEL 系通常为 `openssl-devel`，Debian 系通常为 `libssl-dev`。
- 使用本地 HA 构建回退时，安装机 C 库版本不能新于目标节点。预构建 HA 镜像不继承安装机 ABI。

从源码安装 kube-do 需要 Go 1.27。Release 二进制使用 `CGO_ENABLED=0` 静态链接，安装机不需要 Go。

### 目标节点

- 与 `cluster.yaml` 中 `platform.osFamily` 匹配的受支持发行版。
- root SSH 访问和 Python 3。Debian 与 Ubuntu 目标必须预先安装 Python 3。
- 根文件系统至少 20 GiB 总量和 5 GiB 可用空间。控制平面建议至少 50 GiB；etcd 强烈建议使用低延迟存储。
- 推荐起步规格：控制平面 4 vCPU、8 GiB 内存、100 GiB SSD；Worker 2 vCPU、4 GiB 内存、50 GiB 磁盘。Worker 规格应按实际负载调整。
- 可以访问安装机的 TCP `8080` 和 `5000` 端口。
- 每个节点都可以访问 `<VIP>:<apiPort>`；控制平面节点本地监听 TCP `6443`；控制平面节点之间允许 VRRP 协议 `112`。
- 具备 `ip`、`pgrep`、`mount`、`cp`、`modprobe`、`sysctl`、`swapoff`、`sha256sum`、`tar`、`gzip` 和 `systemctl` 等基础命令。RHEL 系还需要 `getenforce` 与 `setenforce`。

> [!IMPORTANT]
> kube-do 会接管主机配置。安装过程会关闭 Swap 与 zram、关闭 firewalld 或 ufw，并在 RHEL 系目标上禁用 SELinux。请使用专用节点，并在已有环境中运行前确认这些行为符合预期。

目标节点不需要公网访问，也不要求上游 DNS 可用。如果 `/etc/resolv.conf` 缺失，prerequisites 角色会创建占位配置，并从可用的非回环解析器推导集群 DNS 转发配置。

### 网络端口

| 来源 | 目标 | 端口 | 用途 |
| --- | --- | --- | --- |
| 目标节点 | 安装机 | TCP `8080` | 下载已校验二进制和校验文件。 |
| 目标节点 | 安装机 | TCP `5000` | 从私有 Registry 拉取镜像。 |
| 安装机 | 目标节点 | 默认 TCP `22` | Ansible 通过 SSH 执行。 |
| 集群客户端 | 控制平面 VIP | 默认 TCP `16443` | 通过 HAProxy 访问 Kubernetes API。 |
| 控制平面节点 | 本地节点 | TCP `6443` | 本地 kube-apiserver。 |
| 控制平面节点 | 其他控制平面节点 | VRRP `112` | keepalived VIP 选举。 |

## 快速开始

以下命令假设已经为环境准备好 `cluster.yaml`，并且 `kube-do` 在仓库根目录运行或已安装到 `PATH`。

### 1. 安装 CLI

从 [GitHub Releases](https://github.com/kube-dosh/kube-do/releases) 下载发布包，或从源码构建：

```bash
git clone https://github.com/kube-dosh/kube-do.git
cd kube-do
CGO_ENABLED=0 go build -trimpath -o kube-do ./cmd/kube-do
sudo install -m 0755 kube-do /usr/local/bin/kube-do
kube-do version
```

### 2. 创建并校验集群配置

```bash
cp examples/cluster.yaml cluster.yaml
$EDITOR cluster.yaml
kube-do check --config cluster.yaml
```

`check` 会校验配置和内置 Resource Manifest。首次下载前，它会报告资源缺失，但仍会验证所选 Build、平台和配置的内部一致性。

### 3. 下载节点二进制并准备 HA 输入

```bash
sudo kube-do download \
  --config cluster.yaml \
  --binaries-only \
  --cache-dir /var/cache/kube-do
```

该步骤下载目标平台二进制，并把 `spec.registry.image` 固定的 crproxy 容器镜像缓存为 Podman 可加载的归档。只有安装机需要访问 GHCR，目标节点不会直接从 GHCR 拉取镜像。如果 Build 使用带 `source` 和 `digest` 的预构建 HA 镜像，HAProxy 和 keepalived 不会在本地编译，未使用的回退二进制也会被跳过。

### 4. 部署或复用私有 Registry

```bash
sudo kube-do registry \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do
```

如果配置的 Registry 已经可以通过 HTTPS 响应，kube-do 会复用它。否则会通过 Podman 加载已缓存的 crproxy 镜像，生成私有 CA 和服务端证书，渲染 `/etc/kube-do/registry/crproxy.yaml`，并启动 `kube-do-registry.service`。容器使用 host 网络、只读根文件系统、移除全部 Capability，并把 `registry.dataDir` 挂载为持久数据目录。crproxy 管理控制台和管理 API 共用 `5000` 端口，管理员密码只在首次部署时生成到 `/etc/kube-do/registry/crproxy.env`，权限为 `0600`。使用 `--dry-run --output-dir registry-bundle` 可以在不修改主机的情况下查看生成的 bundle。

### 5. 搬运容器镜像

```bash
sudo kube-do download \
  --config cluster.yaml \
  --images-only \
  --cache-dir /var/cache/kube-do
```

节点镜像会直接在 Registry 之间复制，不落本地磁盘，并保留多架构 manifest index。预构建 HAProxy 与 keepalived 镜像会在搬运前后与固定 digest 比对。

### 6. 提供资源下载并安装集群

在单独的终端中持续运行 Download Server：

```bash
sudo kube-do serve --dir /var/cache/kube-do --addr :8080
```

校验 Registry 并开始安装：

```bash
sudo kube-do check \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do \
  --registry

sudo kube-do install --config cluster.yaml
```

常用安装选项：

```bash
sudo kube-do install --config cluster.yaml --check       # Ansible check 模式
sudo kube-do install --config cluster.yaml -v            # 提高 Ansible 详细度
sudo kube-do install --config cluster.yaml --tags ha     # 只执行指定标签
sudo kube-do install --config cluster.yaml --limit cp-1  # 限制目标主机
sudo kube-do install --config cluster.yaml --skip-render # 复用已有渲染结果
```

Download Server 必须持续运行到安装结束。该服务使用无认证的明文 HTTP，只应暴露在受控管理网络中。

### 7. 验证集群

在控制平面节点上执行，或复制 kubeconfig 后执行：

```bash
sudo kubectl --kubeconfig /etc/kubernetes/admin.conf get nodes -o wide
sudo kubectl --kubeconfig /etc/kubernetes/admin.conf get pods -A
```

## 配置

完整示例见 [examples/cluster.yaml](examples/cluster.yaml)。配置使用严格字段校验，未知或拼写错误的字段会直接报错。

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

### 默认值

| 字段 | 默认值 | 说明 |
| --- | --- | --- |
| `platform.osFamily` | `rhel` | `rhel` 或 `debian`。 |
| `platform.arch` | `amd64` | `amd64` 或 `arm64`；必须与 Manifest、目标节点和安装机一致。 |
| `installer.downloadPort` | `8080` | Download Server 端口。 |
| `ssh.user` | `root` | Ansible SSH 用户。 |
| `ssh.port` | `22` | Ansible SSH 端口。 |
| `registry.dataDir` | `/var/lib/kube-do/registry` | Registry 数据目录的宿主机绝对路径，会挂载到 crproxy 容器的 `/var/lib/crproxy`。 |
| `registry.tls.mode` | `selfSigned` | `selfSigned` 或 `provided`。 |
| `controlPlane.apiPort` | `16443` | HAProxy API 入口，禁止设置为 `6443`。 |
| `controlPlane.vrrp.routerId` | `51` | VRRP Router ID，范围 1-255。 |
| `controlPlane.vrrp.password` | `kube-do` | VRRPv2 密码，1-8 个字符，仅限字母、数字、`.`、`_`、`-`。 |
| `cni.name` | `cilium` | 当前仅支持 Cilium。 |
| `cni.kubeProxyReplacement` | `true` | 当前必须启用。 |
| `cni.podCIDR` | `10.244.0.0/16` | Pod 网段。 |
| `cni.serviceCIDR` | `10.96.0.0/12` | Service 网段。 |
| `cni.clusterDomain` | `cluster.local` | 集群 DNS 域。 |

`controlPlane.apiPort` 不能为 `6443`，因为每个控制平面节点上的 kube-apiserver 已监听该端口。控制平面入口会渲染为 `https://<VIP>:<apiPort>`。

### 校验规则

- 集群名、节点名与 DNS 名称必须是合法的小写 DNS 名称。
- 节点地址与 VIP 必须是 IPv4；名称和地址不能重复。
- `installer.address` 只能填写主机名或 IP，不带 scheme 和端口；`registry.address` 必须是 `host:port`。
- `registry.dataDir` 与 `provided` 模式下的 TLS 文件路径必须是绝对路径。
- Pod 与 Service 网段必须是合法且不重叠的 IPv4 网络，并且不能包含任何节点地址或控制平面 VIP。
- `build` 必须是安全的单段路径名称。
- 所选平台必须存在于 Resource Manifest 中。
- `cluster.yaml` 与每份 Resource Manifest 都必须只包含一个 YAML 文档。

### Registry TLS

- **`selfSigned`** 生成 ECDSA P-256 CA、服务端证书和私钥。信任锚固定位于 `/etc/kube-do/registry/tls/ca.crt`，目标节点通过 containerd `hosts.toml` 信任该 CA。此模式拒绝外部 TLS 文件。
- **`provided`** 复用已有证书链，必须同时提供绝对路径的 `caFile`、`certFile` 与 `keyFile`。CLI 探测 Registry 时也使用该 CA。

复用自签证书时会检查 SAN、有效期、证书链和私钥一致性。Registry 地址变化或证书失效时会自动重新生成，不会静默复用旧证书。

crproxy 以容器方式运行，TLS 文件与配置以只读方式挂载。Registry 的 `pull`、`push`、`delete` 和 `catalog` 操作有意保持匿名，以便现有 containerd 客户端无需凭据即可工作。管理控制台和管理 API 由生成的管理员密码保护，并与 Registry 共用 `5000` 端口；因此只能部署在可信管理网络中。

## 运维指南

### 预检

在任何生命周期操作之前执行配置、缓存和 Registry 检查：

```bash
kube-do check \
  --config cluster.yaml \
  --cache-dir /var/cache/kube-do \
  --registry
```

使用 `--strict` 可将警告视为失败。

### 新增 Worker

通过 CLI 添加一个或多个 Worker：

```bash
kube-do node add \
  --config cluster.yaml \
  --role worker \
  --node worker-3=10.0.0.23 \
  --node worker-4=10.0.0.24
```

操作会生成 join command、准备新节点、加入集群、等待 Ready，并且只有在成功后才将变更写回 `cluster.yaml`。如果配置由外部系统管理，可使用 `--skip-config`。

### 新增控制平面节点

```bash
kube-do node add \
  --config cluster.yaml \
  --role control-plane \
  --node cp-4=10.0.0.14
```

kube-do 会创建变更前 etcd 快照，上传新的控制平面证书密钥，加入节点，校验 etcd 成员，并滚动刷新所有控制平面的 HAProxy/keepalived 配置。

### 原地升级 Kubernetes

先校验升级路径：

```bash
kube-do upgrade plan \
  --config cluster.yaml \
  --to-build v1.36.6-kube-do.1
```

执行升级：

```bash
kube-do upgrade apply \
  --config cluster.yaml \
  --to-build v1.36.6-kube-do.1
```

升级允许补丁版本或单次一个 Minor 版本，拒绝降级和跨多个 Minor。kube-do 会准备目标资源、创建升级前 etcd 快照、归档旧控制平面配置、逐节点升级控制平面与 Worker，并刷新 Cilium 和执行验证。

### 回滚升级

```bash
kube-do upgrade rollback \
  --config cluster.yaml \
  --to-build v1.36.5-kube-do.1 \
  --snapshot ./etcd-backups/demo-etcd-20261120T120000Z.db \
  --yes
```

回滚会恢复旧 Build 配置和 etcd 快照。它是状态回滚，不是 `kubeadm` 降级，无法保留所选快照之后写入的数据。

### 备份 etcd

```bash
kube-do etcd backup \
  --config cluster.yaml \
  --backup-dir ./etcd-backups \
  --retain 10
```

快照在第一个控制平面节点上创建，通过 `etcdutl snapshot status` 校验，下载到安装机后再次核对大小和 SHA-256。

### 恢复 etcd

```bash
kube-do etcd restore \
  --config cluster.yaml \
  --snapshot ./etcd-backups/demo-etcd-20261120T120000Z.db \
  --yes
```

恢复流程会创建安全快照、恢复所有 etcd 成员、优先启动主控制平面、重建静态控制平面容器和 kubelet 授权状态、协调 Cilium、CoreDNS 与 Hubble Relay，并等待节点和 etcd 全部健康。

### 检查证书

```bash
kube-do certs check --config cluster.yaml --json
```

默认情况下，90 天内到期会告警，30 天内到期会标记为严重。

### 移除节点

```bash
kube-do node remove \
  --config cluster.yaml \
  --name worker-2 \
  --role worker \
  --yes
```

移除控制平面节点时，还会移除对应 etcd 成员并刷新存活节点的 HA 配置。最后一个控制平面节点不允许移除。

### 卸载集群

```bash
kube-do cluster uninstall \
  --config cluster.yaml \
  --yes
```

卸载会停止 kubelet 和 HA 容器、执行 `kubeadm reset`，并删除所有节点上的 Kubernetes 状态。Registry 数据、资源缓存和 etcd 快照默认保留。添加 `--delete-config` 可在卸载成功后删除 `cluster.yaml`。

## HTTP API

`kube-do daemon` 提供异步生命周期操作，适合平台集成和自动化。

```bash
sudo kube-do daemon \
  --addr 127.0.0.1:8090 \
  --artifact-addr :8080 \
  --cache-dir /var/cache/kube-do \
  --data-dir /var/lib/kube-do/daemon \
  --ansible-dir /opt/kube-do/ansible \
  --api-token "$KUBE_DO_API_TOKEN"
```

核心接口：

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` | `/healthz` | 存活检查。 |
| `GET` | `/api/v1/clusters` | 列出已注册集群。 |
| `POST` | `/api/v1/clusters` | 注册 `ClusterConfig`。 |
| `GET` | `/api/v1/clusters/{name}` | 读取集群详情。 |
| `POST` | `/api/v1/clusters/{name}/install` | 启动异步安装。 |
| `POST` | `/api/v1/clusters/{name}/nodes` | 新增 Worker 或控制平面节点。 |
| `DELETE` | `/api/v1/clusters/{name}/nodes/{node}?confirm=true` | 移除节点。 |
| `POST` | `/api/v1/clusters/{name}/upgrade` | 启动原地升级。 |
| `POST` | `/api/v1/clusters/{name}/upgrade/rollback` | 回滚升级。 |
| `POST` | `/api/v1/clusters/{name}/etcd-backups` | 创建 etcd 快照。 |
| `POST` | `/api/v1/clusters/{name}/etcd-restores` | 恢复 etcd 快照。 |
| `POST` | `/api/v1/clusters/{name}/certs/check` | 检查证书有效期。 |
| `POST` | `/api/v1/clusters/{name}/uninstall` | 卸载集群。 |
| `GET` | `/api/v1/jobs` | 列出任务，可按集群过滤。 |
| `GET` | `/api/v1/jobs/{id}` | 读取任务状态和结果。 |
| `GET` | `/api/v1/jobs/{id}/logs` | 读取任务日志。 |
| `POST` | `/api/v1/jobs/{id}/cancel` | 请求取消任务。 |

API 默认只监听回环地址。需要对管理网络开放时，应启用 Bearer Token，并将 daemon 放在 TLS 终止反向代理或网络访问控制之后。请求体和完整示例见 [docs/api.md](docs/api.md)。

## Build 与发布产物

### Build 与 Release

- **Build** 是不可变资源集合，例如 `v1.36.6-kube-do.1`，固定 Kubernetes、二进制、Chart 和镜像。
- **Release** 是 `kube-do` CLI 的发布版本及其发布归档。

更新 CLI 不会自动改变 Build，创建新 Build 也不一定需要发布新的 CLI。

仓库当前内置以下示例 Build：

- `v1.36.5-kube-do.1`
- `v1.36.6-kube-do.1`

### 创建新 Build

```bash
go run ./cmd/kube-do manifest bump \
  --kubernetes v1.36.6 \
  --build v1.36.6-kube-do.1 \
  --out manifests/builds/v1.36.6-kube-do.1.yaml
```

提交前请审查生成的 Manifest。只更新计划推进的组件版本；kube-do 会解析相关的 kubeadm 与 Cilium 镜像版本，并重新计算变化二进制的校验和。

### CLI 发布产物

发布 GitHub Release 时，[Release workflow](.github/workflows/release.yml) 会执行格式化检查、`go vet` 和启用竞态检测的测试，并构建 Linux `amd64` 与 `arm64` 静态二进制，通过 linker flags 注入版本、提交和构建时间。

产物命名如下：

```text
kube-do_<release-tag>_linux_amd64.tar.gz
kube-do_<release-tag>_linux_arm64.tar.gz
checksums.txt
```

使用前校验下载文件：

```bash
sha256sum -c checksums.txt
```

## 安全模型

kube-do 面向受控、隔离环境。使用前请确认以下运维特征：

- Download Server 使用无认证的明文 HTTP。
- daemon API 默认只监听回环地址；开放到管理网络时应启用 Bearer Token。
- 私有 Registry 使用 TLS。Registry 操作保持匿名以兼容 containerd；crproxy 管理控制台和管理 API 由 `/etc/kube-do/registry/crproxy.env` 中生成的管理员密码保护。
- HAProxy 与 keepalived 使用 `hostNetwork`；keepalived 还使用 `hostPID` 和额外网络 Capability。
- RHEL 系目标节点会按设计禁用 SELinux。
- 目标节点会关闭 Swap、zram、firewalld 与 ufw。
- 预构建 HAProxy 与 keepalived 镜像携带固定的 AlmaLinux 9 运行库基线。遗留本地构建回退继承安装机运行库，并要求 ABI 兼容。

建议控制措施：

- 使用专用管理网络，限制对 `8080` 和 `5000` 端口的访问，包括 crproxy 管理控制台。
- 不要将安装机或 daemon 直接暴露到不可信网络。
- 将 `cluster.yaml`、SSH 私钥、Registry 凭据和 etcd 快照保存在受保护存储中。
- 使用 Bearer Token、TLS 终止和网络策略限制 daemon 访问。
- 将 etcd 快照视为敏感数据，其中包含集群状态。
- 使用前校验 Build Manifest、Release 校验和与镜像 digest。

## 验证状态

项目已在隔离的 libvirt/QEMU 环境中使用空白 RHEL 系与 Debian 系 Cloud Image 进行测试。安装期间目标节点无法访问公网。

已验证场景包括：

- Rocky Linux 9.8、Debian 12、Fedora 44 和 Debian 13 `amd64` 的三控制平面加一 Worker 全新安装。
- 容器化 HAProxy 与 keepalived，包括 VIP 故障切换和节点重启恢复。
- Cilium kube-proxy replacement、CoreDNS 与 Hubble Relay 就绪。
- 固定 digest 的 HAProxy 与 keepalived 镜像搬运、校验和启动，且无需本地编译 HA。
- daemon API 鉴权、集群注册、冲突处理、etcd 备份校验、结构化证书检查、任务取消，以及 daemon 重启后的任务历史恢复。
- Debian 13 `amd64` 完整生命周期：安装、备份、通过 API 移除 Worker、etcd 恢复、控制平面扩容、原地升级、回滚、再次恢复，以及通过 API 卸载。

尚未验证：

- 真实 RHEL 9 物理机、非默认 MTU、复杂交换网络和生产网络行为。
- Ubuntu 22.04/24.04 与 `arm64` 端到端安装。
- 任意安装机/目标机 glibc ABI 组合。
- 长期稳定性、突然断电恢复，以及所有安装中断恢复路径。
- RHEL 系发行版上的完整生命周期演练。当前多节点生命周期验证集中在 Debian 13 `amd64`。

自动化测试覆盖配置解析、Manifest 校验、归档解压安全、下载、Registry 操作、渲染、安装命令构造、任务生命周期与持久化、证书输出解析和备份元数据校验。真实 API 验证脚本见 [docs/e2e.md](docs/e2e.md)。

## 故障排查

### `check` 报告资源缺失

首次下载前这是正常现象。使用与后续命令相同的 `--cache-dir` 执行 `kube-do download --binaries-only` 和 `kube-do download --images-only`。

### Registry 探测失败

- 确认 Registry 监听 `cluster.yaml` 中配置的地址。
- 检查 `registry.tls.mode` 和配置的 CA。
- 确认目标节点可以访问 TCP `5000`。
- 如果复用已有 Registry，确认证书 SAN 包含配置的主机名或 IP。
- 使用 `systemctl status kube-do-registry` 和 `journalctl -u kube-do-registry` 检查服务状态。

### Registry 镜像缺失

当缓存的 crproxy 归档不存在时，`kube-do check` 会报告 `registry-image` 警告。使用相同的 `--cache-dir` 执行 `kube-do download --binaries-only`，并确认 Build 中的 `spec.registry.image` 固定为不可变的 `sha256` digest。

### 安装无法获取二进制

- 确认 `kube-do serve` 在整个安装期间持续运行。
- 确认 `installer.address` 和 `installer.downloadPort` 指向实际服务地址。
- 从目标节点检查到 TCP `8080` 的路由和防火墙规则。
- 确认资源缓存包含所选 Build 和平台。

### 节点无法加入集群

- 检查目标节点 SSH 连通性和 Python 3。
- 确认安装机与目标节点时间同步。
- 确认 VRRP 流量和控制平面 API 路由允许通过。
- 检查是否存在陈旧 Node 对象或未完成的 `kubeadm join`；kube-do 会在重试前尝试重置未完成的加入状态。
- 查看 daemon 任务日志，或使用 `-v` 重新执行 CLI 命令。

### 升级或恢复失败

- 不要启动第二个生命周期操作；daemon 会拒绝同一集群的并发任务。
- 检查任务日志和任务工作目录中的 Ansible 输出。
- 检查节点状态、etcd endpoint 健康和控制平面静态 Pod 状态。
- 如需回滚或恢复，请使用失败操作之前创建的快照。所选快照之后写入的数据不会保留。

### daemon 任务被中断

如果 daemon 在任务运行期间停止，任务会被标记为 `interrupted`，不会自动恢复。重试前应先检查远端状态。确认没有残留 Ansible 进程后，幂等操作通常可以重新执行。

## 开发

前置条件：Go 1.27。原生 HA 构建依赖只在本地构建回退路径中需要。只有执行安装或生命周期 Playbook 时才需要 Ansible。

```bash
CGO_ENABLED=0 go build -trimpath -o kube-do ./cmd/kube-do
gofmt -l ./cmd ./internal ./manifests
go vet ./...
go test ./...
go test -race ./...
```

生成 Ansible Inventory 并执行语法检查：

```bash
kube-do render --config cluster.yaml --out rendered
cd ansible
ansible-playbook -i ../rendered/inventory.ini --syntax-check site.yml
```

针对已有集群运行真实 daemon API E2E：

```bash
KUBE_DO_E2E_CONFIG=/path/to/cluster.yaml hack/e2e-daemon.sh
```

### 仓库结构

```text
kube-do/
├── cmd/kube-do/            # CLI 入口
├── internal/               # 下载、Registry、Manifest、渲染、安装、运维与校验逻辑
├── manifests/builds/       # 每个 Build 一份 Resource Manifest
├── examples/cluster.yaml   # 用户配置示例
├── ansible/                # Playbook、角色与模板
├── docs/adr/               # 架构决策记录
├── docs/api.md             # HTTP API 参考
├── docs/e2e.md             # daemon API E2E 脚本说明
├── .github/workflows/      # 发布与 HA 镜像自动化
├── GLOSSARY.md
├── LICENSE
├── NOTICE
├── README.md
└── README.zh-CN.md
```

`rendered/`、`dist/`、`registry-bundle*/` 与本地 `cluster*.yaml` 等生成目录或文件已由 Git 忽略。

## 文档

- [术语表](GLOSSARY.md)
- [HTTP API 参考](docs/api.md)
- [daemon API E2E](docs/e2e.md)
- [架构决策记录](docs/adr)
- [集群配置示例](examples/cluster.yaml)
- [发布工作流](.github/workflows/release.yml)
- [英文 README](README.md)

关键架构决策：

- [ADR-0001：资源层与集群层分离](docs/adr/0001-kube-do-resource-layer-ansible-cluster-layer.md)
- [ADR-0002：目标节点禁用 SELinux](docs/adr/0002-selinux-disabled-on-target-nodes.md)
- [ADR-0003：首个 Build 的版本基线](docs/adr/0003-first-build-baseline-k8s-1.36-cilium-1.20.md)
- [ADR-0004：使用 CNCF Distribution 而非 Harbor（已由 ADR-0009 取代）](docs/adr/0004-registry-is-distribution-not-harbor.md)
- [ADR-0005：安装机 ABI 兼容性](docs/adr/0005-installer-host-build-abi.md)
- [ADR-0006：多平台 Manifest](docs/adr/0006-multi-platform-manifest-and-debian-arm64.md)
- [ADR-0007：容器化 HAProxy 与 keepalived](docs/adr/0007-keepalived-runs-as-containerd-container.md)
- [ADR-0008：预构建 HA 运行时镜像](docs/adr/0008-prebuilt-ha-runtime-images.md)
- [ADR-0009：使用 crproxy 作为默认私有 Registry](docs/adr/0009-crproxy-as-default-registry.md)

## 贡献

欢迎通过 [kube-dosh/kube-do](https://github.com/kube-dosh/kube-do) 仓库的 Issue 与 Pull Request 参与贡献。

提交时请尽量包含：

- 对问题与预期行为的清晰描述。
- 可复现步骤或相应测试。
- 涉及安装流程、主机配置或资源处理时的验证结果。
- 术语或架构行为变化时，对术语表或 ADR 的同步更新。

提交 Pull Request 前，请执行[开发](#开发)章节中的格式化、vet 与测试命令。

## 许可证

kube-do 使用 [Apache License, Version 2.0](LICENSE) 许可证。你可以按照该许可证条款使用、修改和分发本项目。Apache-2.0 中的专利授权适用于贡献者贡献行为必然涉及的专利权利要求。

Copyright 2026 The kube-do Authors。归属信息见 [NOTICE](NOTICE)。
