# 默认私有 Registry 改用 crproxy 容器镜像

kube-do 的默认私有 Registry 从 CNCF Distribution 原生二进制切换为 crproxy。crproxy 由 CI 构建并发布到 GHCR；每个 Build 在 `spec.registry.image` 中用 `sha256` digest 固定镜像，在 `spec.registry.version` 中记录可读版本。`kube-do download --binaries-only` 只在安装机上拉取该镜像，并按目标平台选择 manifest，写入缓存目录下的 `artifacts/<build>/linux-<arch>/registry-image.tar` 与来源标记；目标节点仍然只从安装机拉取镜像，不需要访问 GHCR。

`kube-do registry` 使用 Podman `load` 缓存归档，再以 systemd 服务 `kube-do-registry.service` 启动容器。容器使用 host 网络、只读根文件系统、`--cap-drop=ALL`、`no-new-privileges`，以 UID/GID `65532:65532` 运行；配置、TLS 证书和私钥只读挂载，`registry.dataDir` 挂载到 `/var/lib/crproxy`。TLS 生成、复用与 CA 输出延续原有行为，containerd 仍通过 `<registry.address>` 的 HTTPS 端点和 `registry_ca_file` 信任 Registry，因此节点侧 provider 不需要修改。

为了不破坏现有节点与 CLI 的推送流程，Registry 的 `pull`、`push`、`delete` 和 `catalog` 操作保持匿名（`allow_anonymous: true`）。crproxy 的管理控制台与管理 API 与 Registry 共用 `5000` 端口，管理员密码在首次部署时生成到 `/etc/kube-do/registry/crproxy.env`（`0600`），不会写入 Resource Manifest 或提交到仓库。部署因此仍要求安装机具备 `podman` 与 root/免密 sudo，并建议只在可信管理网络中暴露 `5000`。

选择容器运行时而不是继续安装原生二进制，是因为 crproxy 目前只发布容器镜像产物；把镜像固定到 digest 后，安装机可以完全离线部署，同时保留单一、可测试的 systemd 启动路径。代价是安装机新增 Podman 依赖；这也意味着“安装机不需要任何容器运行时”的旧约束不再成立。

**Considered Options**: crproxy 容器镜像 + Podman + systemd（选中）；继续使用 CNCF Distribution 原生二进制（无法使用 crproxy 产品能力）；在安装机直接运行 crproxy 原生二进制（上游未发布该产物）；把 crproxy 部署进目标集群（Registry 必须早于集群存在）。
