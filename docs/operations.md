# 运维手册

Virtoka 的控制面命令为 `virtoka`，节点服务为 `virtoka-node.service`，节点管理命令为 `virtoka-node-cli`。
首次部署请使用全新的数据库、凭据和节点身份。更名前的开发版与当前版本的加密数据、备份、发布包和节点协议不兼容，不能原地升级或混用。

## 运行边界

- 一个部署只允许一个 active Panel 进程；
- Panel 使用 PostgreSQL，并强制启用 TimescaleDB；Host 上的 VM、Node Operation journal 和 Meter SQLite 不依赖 Panel 持续在线；
- 一个数据库只允许当前安装的单个 Panel 写入；`panel.lock` 约束本机运行与维护命令，多 Panel/HA 不受支持；
- Host 默认从管理后台经 SSH 安装；没有入站 SSH、但能主动访问 Panel 的 Host 使用后台生成的手动安装包；
- 安装完成后 Node 主动通过 TCP/HTTP/2 mTLS gRPC 连接 Panel；宿主机不开放常驻业务控制端口；
- PVE Host 不配置 API token；Node 只通过本机 `pvesh` 访问 PVE；
- Native Host 不开放远程 libvirt TCP；Node 只连接本机 `qemu:///system`。

## 启动配置

主启动配置使用 root/service-group 可读的 TOML，不提供同名环境变量覆盖。
官方镜像公钥和下载地址使用同目录的可选配置 `os-images.toml`。主配置包含：

- PostgreSQL host、port、database、runtime user、password file 和 SSL mode；
- listen/TLS；
- Node control listen/advertise、逻辑 server name 与私有 CA/server certificate 路径；
- credential keyring path；生产安装固定为 `/var/lib/virtoka/credential.keyring`；
- release trust state/path；
- 受信任反向代理 CIDR（仅 loopback HTTP 模式）。
- 可选的 loopback Prometheus listen；空值关闭指标监听。

套餐、通知、retention、Provider、Host 和业务策略只存数据库并审计。首个管理员是普通平台用户，密码在安装时指定或随机生成，数据库只保存 Argon2id hash；账户资料和密码都不写 TOML。

credential keyring、Web TLS、Node control CA/server identity、SSH maintenance per-Host key、发布签名 key 和 API/session token 是不同密钥域，禁止复用或派生。TOML、数据库密码和证书留在 `/etc/virtoka`；需要原子替换的 keyring 与 `panel.lock` 由服务用户持有并放在 `/var/lib/virtoka`。

## 构建发布包

`scripts/build-release.sh` 只构建未签名目录，包含 `install.sh`、`artifacts/` 和经校验的 `manifest.json`。
版本依次取自显式 `--version`、GitHub 标签名、本地 HEAD 上的唯一标签。没有唯一标签时须指定 `--version`。
产品版本和 `--node-version` 均使用不带 `v` 前缀的严格 SemVer；省略 Node 版本时沿用产品版本。
Panel 和 Node 从同一份源码构建。

### GitHub Actions

`check` 在推送分支和提交 pull request 时运行数据库迁移、API 契约、静态检查和构建。外部 fork 的 PR 和 Dependabot 只运行后端与工作流检查。发布工作流复用完整检查。

| 配置位置 | 名称 | 内容 |
| --- | --- | --- |
| Repository secrets | `HEROUI_AUTH_TOKEN` | HeroUI Pro 构建凭据 |
| `release` Environment secrets | `VIRTOKA_RELEASE_SIGNING_KEY_PEM` | 未加密的 Ed25519 PKCS#8 私钥，完整多行 PEM |
| `release` Environment variables | `VIRTOKA_RELEASE_TRUST_KEY_PEM` | 对应的 Ed25519 公钥，完整多行 PEM |

将 `release` 环境的部署规则设为仅允许 `main` 分支，不允许标签。私钥只放在该环境里。安装者需从独立渠道取得公钥和指纹。

在 `main` 分支历史中的提交上推送不带 `v` 前缀的 SemVer 标签会自动发布。构建期间可以继续推进 `main`。

1. `release` 工作流在 AMD64 和 ARM64 Runner 上构建 Panel，分别上传清单与未签名文件。
2. 默认分支上的 `sign` 工作流检查构建提交属于 `main` 历史，核对清单版本和架构并签名。签名步骤结束后，同一 Runner 下载构建文件，验签并核对摘要，生成双架构压缩包和 SHA-256 校验文件。
3. 只有独立的发布任务能写入 GitHub Release。签名和发布前都会核对标签仍指向构建提交。

Panel 和 Node 按 SemVer 优先级比较版本，只接受更高版本。构建元数据（`+` 后缀）不影响优先级。重试同一次更新必须使用相同的签名清单，修订已发布的版本时使用新版本号。签名密钥轮换使用独立的信任序号。

试构建时在 `Actions → release → Run workflow` 选择 `main` 并填写 `version`。从后续 `sign` 工作流下载包含两个架构的 `virtoka-linux` 制品。手动运行不会创建或更新 GitHub Release。

### 本地离线签名

将未签名目录复制到独立签名主机。使用预先审核的 `virtoka-release`，不要运行构建目录中的程序。版本、架构和数据库架构版本应与待发布清单一致。

```bash
virtoka-release --bundle /srv/virtoka-0.0.1-alpha.1-linux-amd64 \
  --version 0.0.1-alpha.1 --node-version 0.0.1-alpha.1 --panel-arch amd64 --schema 0 \
  --signing-key /root/release-signing.pem --trust-key /root/release-trust.pem
```

从签名目录的上一级打包并生成校验文件。

```bash
cd /srv
name=virtoka-0.0.1-alpha.1-linux-amd64
tar -czf "$name.tar.gz" "$name"
sha256sum "$name.tar.gz" > "$name.tar.gz.sha256"
```

Panel 默认从 `Ithildur/virtoka` 获取 GitHub Releases，更新时按自身架构选择制品。部署容量按 [容量与性能验收](capacity.md) 独立确认。

## Panel 干净安装

从独立渠道取得 release archive、archive checksum、`release-trust.pem` 和该公钥 DER 的 SHA-256。以下命令中的路径和 fingerprint 必须由管理员替换为实际值；所有验证完成前不执行包内脚本：

```bash
set -euo pipefail
RELEASE=/root/virtoka-0.1.0-linux-amd64.tar.gz
TRUST=/root/release-trust.pem
EXPECTED_TRUST_SHA256=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef

test "$(openssl pkey -pubin -in "${TRUST}" -outform DER | sha256sum | awk '{print $1}')" = "${EXPECTED_TRUST_SHA256}"
(cd "$(dirname "${RELEASE}")" && sha256sum -c "$(basename "${RELEASE}").sha256")
tar --extract --gzip --file "${RELEASE}" --directory /root
BUNDLE=/root/virtoka-0.1.0-linux-amd64
test "$(readlink -f "${TRUST}")" != "$(readlink -f "${BUNDLE}/release-trust.pem")"
openssl pkey -pubin -in "${TRUST}" | cmp - "${BUNDLE}/release-trust.pem"
openssl pkeyutl -verify -pubin -inkey "${TRUST}" -rawin \
  -in "${BUNDLE}/manifest.json" -sigfile "${BUNDLE}/manifest.sig"
jq -r '.artifacts[] | [.file, (.size|tostring), .sha256] | @tsv' "${BUNDLE}/manifest.json" |
while IFS=$'\t' read -r file size digest; do
  path="${BUNDLE}/artifacts/${file}"
  test -f "${path}" || path="${BUNDLE}/${file}"
  test "$(stat -c %s "${path}")" = "${size}"
  test "sha256:$(sha256sum "${path}" | awk '{print $1}')" = "${digest}"
done
sudo "${BUNDLE}/install.sh" install --trust-key "${TRUST}"
```

安装时选择直接 HTTPS 或显式的 loopback HTTP + trusted proxy。新安装采用 PostgreSQL 18 和 TimescaleDB。安装器从签名 release 的 `database_runtime` 读取两个上游版本和仓库签名密钥指纹。仓库缺少指定版本时安装停止。安装成功后，`/etc/apt/preferences.d/virtoka-database` 固定完整软件包版本。若主机已有符合主版本要求的 PostgreSQL 和 TimescaleDB，且由管理员自行维护，安装器保留现有软件包和更新策略。

安装器随后创建无 DDL 权限的 runtime role，以及仅供 root 停服迁移/恢复使用的 database-owner superuser。数据库和应用 schema 归后者所有，Panel service 只获得业务表 DML、序列和只读投影权限。TimescaleDB 的 `timescaledb_pre_restore()` 会设置受限恢复参数，数据库切换还必须停止由 PostgreSQL superuser 持有的 Timescale scheduler，因此不能把恢复账号伪装成普通 owner。该账号不进入 service 配置或运行进程。两份密码分别写入 0600 文件，owner credential 不写普通 TOML、不向 Panel service 开放。随后生成 credential keyring、TLS（自签或管理员提供）和单一 TOML，使用 owner 执行 PostgreSQL migration，并以普通用户模型创建首个管理员。最后执行 `systemctl daemon-reload`、enable、restart，并分别报告 Panel、schema/keyring、Node channel 和 Meter readiness。

监听方式、地址、TLS 文件和管理员密码在创建系统用户、安装数据库包或写入配置前完成交互与校验。输入结束或校验失败不会留下首次安装状态。管理员密码接受有效 UTF-8，至少 15 个字符且最多 1024 字节；提供的 TLS 证书与未加密私钥必须匹配。

安装器固定连接 `/var/run/postgresql` 的 5432 端口，并核对实际服务的 PostgreSQL 主版本。
已有集群必须由 `postgres` 拥有，且该端口对应 release 要求的版本；版本或端口不符时安装失败，
不会自动迁移、改端口或接管其他集群。TimescaleDB 配置和重启只针对选定集群。

首次安装在确认数据库和角色名未被占用后，以 root-only `install-pending.json` 记录本次签名 release 的所有权。初始化完成前失败，只清理本次创建的数据库、角色、凭据、配置和 release slot；断电或强制退出后，重新执行同一签名安装包可清理残留并重新安装。清理失败时保留记录和凭据，排除故障后再重试。不同 release 或正在运行的 Panel/updater 不能执行这项清理。安装器不会接管已有同名数据库，也不会清理无关文件。

数据库初始化和首个管理员创建完成后，安装器移除初始化记录，再安装服务单元并启动服务。此后失败使用同一 release 的 `--overwrite` 修复，不回滚已经初始化的业务状态。

包内公钥不能为同一个尚未信任的包自证；缺少带外 trust anchor 时必须停止安装。

正常 release key 轮换必须由当前离线 key 签署下一条 trust record，再由管理员使用有权 API token 或近期认证浏览器会话提交；Node 在下一次已签名更新时验证整条连续链。已安装版本仍绑定原签名公钥，Node 安装包及控制面备份中的 release-trust.pem 随该版本保存；当前信任代次和完整轮换历史由数据库保存。若旧私钥丢失或疑似泄露，不接受 Web、SSH 或网络下载提供的“自动 re-anchor”。停止 Panel 和所有写操作，使用另一可信设备核验新的完整安装介质、公钥 fingerprint 和制品摘要，备份业务状态并执行人工重建/恢复；所有 Host 重新 Enrollment 后，逐 Host 记录旧 identity/release trust 撤销和新的 fingerprint。旧 key 仍可签名时不得把失陷恢复伪装成普通轮换。

## 数据库维护周期

[PostgreSQL 18 的社区支持](https://www.postgresql.org/support/versioning/)截至 2030 年 11 月 14 日。TimescaleDB 有独立的[版本兼容矩阵](https://www.tigerdata.com/docs/deploy/self-hosted/upgrades/upgrade-pg)。维护窗口还要考虑操作系统及两个软件包仓库对相应发行版和架构的支持。

固定版本的集群需要单独安排补丁更新。升级前核对两个项目的发行说明、安装顺序和 APT 固定版本。Panel 更新不会代为安装数据库补丁。

恢复归档要求目标库的 PostgreSQL 主版本和 TimescaleDB 扩展版本与备份一致。跨主版本升级前，先在原版本组合上验证备份可恢复，再按 TimescaleDB 的升级流程迁移数据库。升级完成后重新备份，并在新版本组合上演练恢复。

## Host Enrollment

SSH 是默认路径。手动安装只解决 Panel 无法入站 SSH、而 Host 仍能主动访问 Panel HTTPS 与 control
endpoint 的少数部署，不是另一套 Node 生命周期。

### SSH：1. 固定 host key

在 Host 页面输入 SSH address/port，只执行 host-key probe。后台展示 Ed25519 fingerprint；管理员必须通过宿主机控制台、受信任资产系统或其它带外渠道核对后确认。

禁止 `StrictHostKeyChecking=no`、无提示 TOFU 和连接失败后的自动替换。地址变更只有在相同 host key 与 installation ID 下重新验证后才生效。

### SSH：2. 一次性 bootstrap

确认 host key 后，管理员在当前页面输入 root SSH password 或 private key，并选择 `pve`/`native_qemu` profile。credential 只保留在当前请求进程内存：

- 不写数据库、Operation、Audit、日志或临时文件；
- 不进入浏览器 local/session storage；
- 页面离开、失败或完成立即清空；
- Manager 进程中断后不能恢复，重试必须重新输入。

Host 架构支持不是由通用 `linux/arm64` 制品名推断，而是固定矩阵：

| Profile | AMD64 | ARM64 |
| --- | --- | --- |
| `pve` | 稳定 | 稳定；实际虚拟化能力由 PVE API probe 决定 |
| `native_qemu` | 稳定 | 实验性，Enrollment 必须勾选 `allow_experimental_arm64` |

实验性授权只对本次 Native Enrollment 生效；PVE/ARM64 与 PVE/AMD64 一样依赖本机 PVE API 的实际 capability。ARM64 Host 完成 probe 后，平台从该 Host 的 `aarch64`/`virt` capability 初始化 CPU、磁盘总线和 Guest Agent 默认值。ARM64 的 cloud-init 与 rescue seed 固定使用独立的只读 VirtIO Block 高位槽，不继承系统盘 VirtIO-SCSI controller 的 IOThread；x86 继续保留 SATA CD-ROM ABI。Host capability 必须同时证明系统盘和 seed 总线。普通媒体挂载仍要求当前 VM 具有 SATA 能力，没有该能力时操作不会开放。Catalog image、精确 machine ABI、固件和迁移目标仍须同架构匹配，不能把二进制可运行等同于 Guest 或 hybrid migration 已通过生产验证。

Cloud-Init/ConfigDrive 是 Guest 启动阶段消费的期望配置通道。Native 与受管 PVE QEMU 共用初始化内容模型；PVE 将其保存到带标记的只读普通磁盘 scsi30。受支持 Linux 的网卡、地址刷新保持初始化身份与用户配置，只更新网络；用户、SSH host key 等首次模块不重跑。Windows 网卡增删和地址初始化刷新明确不支持。地址重分配保留 NIC ID、MAC 和槽位：先预留新租约并应用后端网络策略，精确读回成功才释放旧租约。计量绑定 NIC/接口槽位，不绑定 IP。改密共享同一新密码意图，同步受支持初始化盘并尝试 Agent；只有初始化已准备好时才允许提示待 Panel 停开机应用。LXC 使用独立容器通道。

Windows 镜像使用 Cloudbase-Init 的 ConfigDrive user data 设置时区。模板须启用 `UserDataPlugin` 和
`process_userdata`，可用的 IANA 时区取决于镜像内的映射版本。PVE LXC 安装需要目标存储上已登记的受管
Linux 容器模板副本。模板须包含 `root` 账户和 `tzdata`，PVE 在启动时按容器配置的 `timezone` 设置客户机时区。

系统盘默认使用 `cache=none`、`aio=io_uring`、Discard、VirtIO SCSI 和 IOThread。Native 每个 VM 只有
一个共享的磁盘 IOThread；PVE 的稳定公开 ABI 是 `virtio-scsi-single`，因此每块受管磁盘由 PVE 建立
独立 controller/IOThread。不要为了 RAID 后端关闭 IOThread：它隔离 QEMU 主事件循环，不增加阵列容量。
防止邻居 VM 拖垮共享阵列依赖 Profile 的逐盘 IOPS/BPS 上限、Storage Pool qualification 和容量调度。

Panel 在固定 host key 下上传包内精确 artifact 和唯一 installer 到随机 staging，校验 signature/version/digest/size/OS/architecture/profile 后执行固定路径与固定参数。用户输入不得拼入 shell command。

SSH 和手动首次接入提交成功后，Panel 在最多 30 秒内执行一次状态与监控采集。Native 尚无 CPU 计数基线时，间隔 1 秒补采首条有效样本；采集失败只记录日志，不撤销已完成的接入。后续状态同步仍为 15 秒、监控采集仍为 60 秒。

Native 主机按 Host ID 奇偶交错执行完整库存同步和电源状态采集。正常情况下每 30 秒核对一次主机能力、磁盘、配置和容量预留。两次完整同步之间，Panel 只接受归属标记、绑定代次和配置摘要都匹配的电源状态。状态采集不会延长库存有效期，也不会清除过期标记。首次同步、故障恢复、手动刷新和任务完成回读都读取完整库存。

Panel 启动时，每台主机可独立等待控制连接建立，最长 90 秒。等待连接不占用同步并发名额。最多同时同步 16 台主机，每台从取得名额开始计时，超时为 2 分钟。上一次轮询仍在等待或执行时，下一轮跳过该主机，其他主机照常刷新。

SSH installer 不调用 package manager；它只安装签名 release、控制身份、专用系统用户和 systemd unit，
然后启动 Node。Node 建立 mTLS control lane 并通过 hello 后，Panel 才调用固定的 `host.initialize`；
该 RPC 由 Node 通过独立 transient unit 执行与本机 `virtoka-node-cli init` 相同的幂等初始化，并安装维护策略。
PVE Node profile 继续使用本机 PVE 工具并补齐平台工具。Native Node profile 直接复用已经可用的 KVM/libvirt，
不安装、替换或重启其虚拟化软件；只有未发现任何现有运行时的空白宿主机才安装并启动平台支持的
libvirt/QEMU 和平台工具。配置重置不会触发已存在依赖的重复安装。PBS client 是可选的专用依赖，不自动为
所有发行版添加 Proxmox 软件源；安装并通过 root-owned executable 检查后，Node probe 才把
`repository_support.pbs` 置为 true。缺少某个客户端只收窄该 Host 的仓库列表和操作能力，不触发协议
替换、Panel 中转或在线下载二进制。

Provider profile 独立于 Node profile：`native_qemu` 表示 Panel 直接持有配置权威；`virtfusion` 表示先以
兼容模式接管 VF 实例，运行操作保持可用，显式接管配置权时保存完整加密恢复包。接管后无法将配置权交回 VF。
已有 Server 时不直接切换 Provider profile。

Native 初始化按实际架构安装 QEMU/UEFI：Debian/Ubuntu AMD64 使用 `qemu-system-x86` + `ovmf`，ARM64 使用 `qemu-system-arm` + `qemu-efi-aarch64`；EL9 分别使用 `edk2-ovmf` 或 `edk2-aarch64`。libvirt 以实际 systemd 部署模式启动：已有 monolithic `libvirtd` 时保留该模式，否则启用 modular `virt*qemud`/network/storage 等 socket；Node 同时兼容 `/run/libvirt/libvirt-sock` 与 `/run/libvirt/virtqemud-sock`。

GitHub 发布包包含 AMD64 和 ARM64 的 PVE 与 Native Node，Native/ARM64 为实验性支持。本地构建时，`--node-arches` 必须包含 AMD64 和 Panel 自身的架构。ARM64 Panel 使用 `--panel-arch arm64 --node-arches amd64,arm64`。

Manager 为 Host 签发独立 Ed25519 mTLS 客户端证书。installer 创建 installation ID、专用系统用户、单一 Daemon unit、控制证书目录和只允许固定 `restart` 的 forced-command authorized key。Node 启动后主动连接配置的 Panel control endpoint；Manager 只有在证书指纹、HostID、installation ID、profile、hello 和 capability 全部一致后才激活身份、把 Host 标记 enrolled，并删除 staging、丢弃 bootstrap credential。

### 手动安装（无入站 SSH）

在 Host 创建页选择“手动安装包”，不填写 SSH address/port。选择目标架构后下载 Host 专属 archive；
Native/ARM64 仍须显式接受实验性支持。archive 包含当前签名 release 的 manifest、trust、Node artifact、
installer、control CA 和非 secret 配置，不包含配对码、控制私钥或 SSH maintenance key，可以通过管理员现有
的可信文件传输渠道提前送到 Host。

解压 archive，在其根目录先执行：

```bash
sudo ./node-installer.sh manual-install . node-package.env
```

installer 完成 release、目标架构和 profile 验证后会等待 code。此时再在后台开启配对；code 只显示
一次并在 5 分钟后失效，整个 Panel 同时只允许一个窗口。code 从终端 stdin 输入，不进入 argv、
environment 或磁盘。
Node 在本机生成控制私钥，通过配置的 exact HTTPS Panel origin 提交 CSR，安装返回的证书并启动 Daemon。
control lane 建立后，Panel 先调用 Node 初始化，再执行 Provider probe 和 health；也可在目标机直接运行
`sudo virtoka-node-cli init` 复核或补齐依赖。Panel 只有在 exact 新证书主动建立 mTLS control lane，且 hello、Provider probe 与 health 全部通过后才把
Host 标记 enrolled。

Panel origin 的 HTTPS 证书链必须已被 Node 操作系统信任；浏览器里临时接受自签名证书不能建立 Node 信任。
使用企业私有 CA 时，先通过组织既有配置管理把该 CA 安装进 Host system trust，再运行 installer。

取消、超时或 Panel 重启会关闭窗口；重新开启后可用同一 release 的 installer 重试，Node 会复用本机
installation ID 和未完成的配对 key。若 Panel release 已切换，先执行 `sudo virtoka-node-cli reset`，再下载
新 package。手动接入不会创建虚假的 SSH 地址、host key 或 maintenance identity；后续升级和业务控制仍走
control/release lane。

`virtoka-node` 只作为 systemd Daemon 运行；本机管理统一使用要求 root 的 `virtoka-node-cli`。两个命令入口是
同一签名 release artifact 的硬链接，安装、更新和回滚始终保持同一版本。Daemon 不提供 `--init-*`，
也不把一次性 code 混入常驻启动参数。`virtoka-node-cli pairing identity` 和 `pairing complete` 是 installer
使用的窄命令；两个入口都可用 `--version` 只读输出当前构建版本。`virtoka-node-cli init` 是可重复的本机依赖
初始化，管理员还可手动使用 `pairing repair` 和 `reset`。

systemd 固定启动 `/opt/virtoka-node/supervisor/current`，而不是跟随 `current` release 软链。旧 Daemon 在候选只读
probe 完成前持续运行；切换时固定 supervisor 启动候选，并要求本地状态恢复和四条主动 mTLS control lane
全部完成握手。候选超时或退出时 supervisor 在宿主机本地恢复 previous identity、capability 和 release link，
不依赖 Panel 再发 RPC，也不把 SSH 当作自动恢复通道。commit 后固定的 supervisor `current` 更新为候选
版本；Node release slot 只保留 current/previous 两份。Panel 协调卸载成功时 Daemon 先向 supervisor 写入 `removed` 终态，再在响应提交后退出；
supervisor 以成功状态结束，已删除 unit 的缓存 `Restart=on-failure` 不会重新拉起 Node。

KSM 是作用于整台宿主机的虚拟机内存策略，产品入口归入虚拟机设置的“计算与机型”，与其余虚拟机设置共用一个表单；它不是逐台虚拟机的创建默认值。
全局默认开启，单台 Host 可跟随全局、显式开启或显式关闭。Node 探测宿主机实际提供的 systemd unit：
存在 `ksmtuned.service` 时以它表示持久策略，并兼容同时提供 `ksm.service` 的传统布局；否则回退到
`ksm.service`。`/sys/kernel/mm/ksm/run` 单独表示当前内核扫描事实；`ksmtuned` 因内存压力暂停扫描
不等于策略被关闭。
Panel 的 Host 同步只在持久策略偏离时调用固定 `host.ksm.apply`，实际执行由 root transient unit 运行
`virtoka-node-cli ksm enable|disable`，不放宽常驻 Daemon 的内核 tunable sandbox。管理员也可在 Host 本机
运行同一 CLI 命令；Panel 会在下一轮健康同步中按当前全局/单机策略收敛。

`node-package.env` 是 Panel 生成的安装输入，不是长期配置文件。需要改变公网入口时先修改 Panel 的
`http.origin` 或 `control.advertise`，再重新下载 package；不通过编辑 package 或增加通用 init 参数建立
第二套配置来源。

节点身份或持久化状态与当前版本不兼容时，执行：

```bash
sudo virtoka-node-cli reset
```

命令要求两次确认，停止并禁用 `virtoka-node.service`，然后把 `/etc/virtoka-node`、Node state、Meter store 和
maintenance 公钥分别移动到原路径的 `.bak`。默认拒绝覆盖已有备份；明确执行
`sudo virtoka-node-cli reset --force` 时，在同样的两次确认后用当前内容替换对应 `.bak`。完成后重新接入 Node；release slot、
systemd unit 和 Provider 数据不变。

同一 release 的覆盖安装保留 installation ID、Operation journal 和 Meter SQLite，并固定执行 `systemctl daemon-reload`、`enable`、`restart`。已接入 Node 的 release 变化只走平台 release transaction；未完成接入时先 `reset`。profile 变化必须先开启维护模式、移除，再重新接入。

Node 的 `/etc/virtoka-node/control/client.pem` 是 0600 的单一证书/私钥 bundle，轮换时以同目录临时文件加 `rename` 原子替换；`client.next.key` 只在 pending 阶段存在。Node systemd unit 只额外允许写 `/etc/virtoka-node/control`。Panel 的 `/etc/virtoka/control` 由 `root:virtoka` 管理并只向服务组开放该目录的续签写权限，不把整个 `/etc` 设为可写。

控制 endpoint 必须是 Node 可达的明确 TCP 地址。原生 gRPC 使用 TCP/HTTP/2，不使用 UDP；防火墙封 UDP 无需降级。若网络只允许 HTTP/1.1，当前部署不受支持，因为 HTTP/1.1 不能保留原生 gRPC 双向 stream 语义。

## Host 日常健康

分别监控：

- mTLS control lane、Daemon 和 Driver；
- controller lease；
- UTC clock skew；
- journal/Meter SQLite 可写性和磁盘余量；
- current/previous release slot；
- Meter backlog、sequence gap 和计量源完整性。
- `repository_support` 与实际已安装的固定仓库客户端一致；软件包被移除后，下一次 Provider probe
  必须收窄可选仓库，既有备份事实保持可读但不能继续向该 Host 派发对应协议操作。

Host 离线时 observed state 标记 stale。lease monitor 每 15 秒以有界并发和 10 秒逐 Host deadline 实际续租，不用缓存 expiry 伪装连通。续租失败只暂停该 Host 的远端 dispatch 与 Meter ACK，其他 Host 和平台本地管理继续；monitor/PostgreSQL 全局故障才使 Panel 整体只读。所有远端写操作仍要求实时 Binding、capability 和 lease，不能使用旧缓存执行。

SSH address、host key 和 maintenance key 是安装/重启修复事实，不由每轮业务 health 冒充探测。需要修复时执行显式、固定 host key 的 maintenance 检查。

## 镜像订阅与宿主机下载

在管理端「镜像 → 镜像订阅」导入订阅名称、公开 HTTPS 地址和可信 Ed25519 公钥 PEM。地址可填写镜像桶根地址或其 `/catalog.json`。每个源分别验签和同步，首次导入不会下载镜像文件。Panel 启动时及之后每 6 小时检查启用的源，每个源单次检查限时 30 秒。失败保留上次有效目录，不影响 Panel readiness。

Panel 启动时从主配置同目录的 `os-images.toml` 注册默认官方源，默认路径为 `/etc/virtoka/os-images.toml`。若手动订阅已使用相同的名称或地址，两者分别保留自己的公钥、同步状态和版本序号。未配置文件时仍可导入手动订阅。移除文件后重启会暂停已有官方源，保留已入库的镜像和上次验证的下载地址。

镜像列表和详情标记同名冲突。创建或重装时，同名可用镜像优先选用手动导入的单个镜像，其次是手动订阅，最后是系统订阅。可在后台停用不需要的镜像。暂停订阅只停止同步。

文件格式见 `configs/os-images.toml.example`；
本地 `configs/os-images.toml` 由 Git 忽略：

- `catalog_public_key_pem`：必填，完整 Ed25519 公钥 PEM，包含 BEGIN/END 行；
  必须与 `os-images` 发布 Catalog 使用的私钥匹配。
- `r2_base_url`：必填，镜像桶的公开 HTTPS 根地址，例如 `https://images.example.com`，
  不含对象路径、查询参数或凭据。桶根目录须发布签名 `catalog.json`。

Catalog 使用 `virtoka-image-catalog/v2`，镜像 revision 的 `object_key` 是桶内相对对象路径；
不接受旧版 `url` 字段、绝对路径或 `..` 路径。Panel 验证原始 manifest 的 Ed25519 签名后，
将对象路径与该订阅的根地址组合为完整 HTTPS 下载地址。更换默认源的 R2 地址只影响该源。
新下载任务使用当前配置；已准备的任务继续使用原先授权的地址。
自定义镜像使用各自的来源 URL。Catalog 签名、SHA-256 和大小校验始终生效。
需要启用官方订阅同步时，按示例填写配置并手动复制到主配置同目录，然后重启 Panel。
文件存在时，Panel 和 `check` 会校验内容；格式或公钥无效时报告错误。
安装脚本不读取、生成或覆盖此文件。
文件须为普通文件，禁止组和其他用户写入，并允许 Panel 服务用户读取。
公钥和公开下载地址可使用 `root:root`、权限 `0644`。
备份仅在文件存在时收录；恢复仅在备份包含该文件时写入，否则保留目标上的本地配置。

真实环境的发布验收单独执行：在 PVE 和 Native Host 上分别从配置的 R2 域名预热
一个官方镜像，核对对象路径、摘要和大小；准备下载任务后更换域名并重启，确认该任务
仍使用原授权地址、新任务使用新域名。完整备份恢复后，核对独立配置文件内容及权限，
再运行 `check` 并同步 Catalog。

Catalog 验签或同步异常按以下顺序定位：

1. 在 Panel 日志中按订阅 ID 查找本次失败，区分 DNS/TLS/HTTP、超时、JSON/schema、
   Ed25519 签名和 sequence 回滚。不把错误中的远端响应或 source URL 复制进 Audit。
2. 只读查询 `image_subscriptions`，核对 `accepted_sequence`、`manifest_digest` 和
   `synced_at`。`accepted_sequence` 为 0 表示该源尚未成功应用目录。
3. 核对 Panel 主机的 UTC 时钟、DNS 和到 `<r2_base_url>/catalog.json` 的 HTTPS 出站连通。
4. 签名、canonical manifest 或 sequence 检查失败时，核对 `os-images.toml` 中的公钥与
   `os-images` 发布的 Catalog、签名和公开 provenance。公钥更换须使用发布方确认的公钥；
   不降低数据库 sequence 水位或修改 Catalog 内容让它通过。

首次使用或预热时由 Node 下载镜像。已有订阅缓存由 Panel 每周一 00:00 UTC 起调度检查，
下线或繁忙的目标恢复可调度后补做；检查时间入库，重启不会重复安排本周已经执行的检查。
目录元数据的同步不触发缓存实时更新。摘要变化时复用现有 ImageImport 下载、校验和发布，
成功后新任务使用替换后的缓存，旧缓存的读取任务结束后由 ImageDelete 清理；失败保留原缓存，
下周再检查。已有虚拟机使用独立磁盘，不依赖缓存保留历史版本。
创建或重装等待订阅镜像下载时，若源站返回 404，Panel 只检查该镜像所属的签名目录，必要时立即刷新一次。若同一系统有格式和 Guest 契约相同的新版本，原任务自动改用新版，任务步骤记录旧、新修订。再次遇到 404、没有新版或契约不兼容时，任务失败。可用旧缓存仍可直接创建实例，缓存表显示是否有更新。
启用且仍在签名目录中的当前版本持续保留。禁用或从签名目录下架后，Panel 清理无引用的订阅副本。正在读取的副本、挂载的 ISO、活动救援会话和有依赖的磁盘在引用释放后清理。重新上架保留原启用设置，首次使用时按需拉取。Host Enrollment 不下载镜像。
Host 退出维护后，Panel 才为它安排新的回收任务。同一版本在不同存储上的副本可以独立回收。节点报告 Provider 忙或暂不可用时，Panel 会在后续轮次重试。其他明确拒绝会停止该副本的自动回收，管理员可查看失败任务，处理原因后重新提交删除。
在「镜像订阅」中可查看同步状态并单独执行「立即同步」。宿主机下载失败时：

1. 在镜像详情的目标表确认 Revision、StoragePool/StorageLocation、所属 Host 或共享属性、copy state
   和 ImageImport Operation。PVE 共享池的执行 Host 是内部调度事实，不属于副本身份或公开目标契约。
2. 先核对该 Host 的 mTLS control lane、controller lease、Provider image capability、目标存储容量和
   Node 返回的有界错误。`source unavailable` 表示 Node 到对象 origin 的 DNS/TLS/HTTP 或读取失败；
   Panel 不能代为下载或中转字节。
3. digest、字节数或格式不匹配是内容无效，不通过手工改数据库期望或覆盖不可变对象处理。
   修复镜像仓库发布输入，并以更高 Catalog sequence 发布新 Revision。
4. `missing` 或 `failed` 目标可从同一目标表显式重试。`staging`、`deleting` 或 Operation
   `uncertain` 先按 Node journal、Provider task 和实际存储对象做只读对账；不重复拉取、不人工删除
   Provider 文件，不解除资源锁。

## Panel 运维指标

新安装在 `127.0.0.1:18008` 提供 `GET /metrics`，只允许显式 loopback IP；已有配置未设置
`metrics.listen` 时保持关闭。若使用同机 Prometheus 或采集 agent，直接抓取：

```yaml
scrape_configs:
  - job_name: virtoka
    static_configs:
      - targets: [127.0.0.1:18008]
```

应用只输出自己拥有的业务运行事实：

- `virtoka_http_request_duration_seconds{method,route,status_class}`：API/health 延迟；`route` 是已匹配的路由模板，认证拒绝也归属到该模板。未匹配路径、方法不匹配、路径重定向及路由匹配前的边界拒绝统一为 `unmatched`，不包含资源 ID 或原始 URL；
- `virtoka_operations{state,type}`、`virtoka_operation_oldest_age_seconds{state}`：当前非终态 Operation 数量和最老年龄；
- `virtoka_scheduler_lag_seconds{worker}` 按任务报告距下次计划运行时间的超期秒数。指标采集按整轮统计，单台主机的采集失败见 Panel 日志。
- `virtoka_node_connected{host_id}`、`virtoka_node_rpc_duration_seconds{method,result}`：Node control lane 与 unary RPC 结果；
- `virtoka_meter_backlog_bytes{host_id}`、`virtoka_meter_ack_lag_seconds{host_id}`：Node 报告的未 ACK 字节与最近 durable ACK 水位年龄；判断 ACK 停滞时两者组合使用；
- `virtoka_outbox_pending{channel}`、`virtoka_outbox_oldest_age_seconds{channel}`：`event` fan-out、`webhook` 和 `mail` 三个固定通道；
- `virtoka_metrics_collection_success`：本次 scrape 是否在三秒内完整读到 durable snapshot。

PostgreSQL connection/lock/WAL、Timescale job、磁盘和主机资源继续由 PostgreSQL、TimescaleDB
及 node exporter 采集；Panel 不复制这些 exporter 已有的指标。告警阈值由部署容量和 SLO 决定，不写进业务策略。

## 管理面日常处置

VirtFusion 接管只接受宿主机探测到的 VF 8.x 版本。Node 从已安装 hypervisor 应用的 `config/app.php` 读取版本，预览和认领元数据前都会校验。版本过低、未知或高于支持范围各有对应错误。

VF 8 导入后、接管配置前，VF 网络服务负责加载原 TAP 上的过滤规则。Node 核对 TAP、持久化规则和内核中的分发入口、链与集合。此时受保护网卡不能换址或删除，实例不能重装或跨宿主机迁移。

显式接管前先关机。Panel 核对 VF 8 默认桥接过滤中的单 MAC 地址绑定，保存包含原规则的加密恢复包。对带有 `nft-primary.skip` 或 `nft-secondary.skip` 的网卡，Node 用 `server.json` 核对对应 TAP，接管后继续跳过 IP 白名单校验。独立的 `vffw` 防火墙、额外 MAC 或无法识别的绑定会阻止转换。接管成功后，实例使用 Native TAP、地址过滤和防火墙，启动时无需加载原 VF 规则。原宿主机上的 VF 表不由 Node 修改。接管不可撤销。

导入前，确保映射的网络在宿主机所在可用区已配置与 VF 相符的地址池、网关和可用范围，并选择匹配的套餐。Node 从 VF 的 `server.json` 读取原地址，按 TAP 和 MAC 核对网卡。Panel 将原地址和路由前缀纳入 IPAM，冲突时停止导入。防火墙白名单和链路本地地址不参与分配。

接管后可直接按 Native 方式重装，沿用 IPAM 中的原地址，无需先换址、改名磁盘或补建初始化盘。同一网络内的多张网卡分别保留各自的 MAC 和地址。路由模式下，初始化盘同时配置 IPv6 中转地址及委派前缀内已启用的业务地址，已停用的地址不导入。多 IPv4 网卡按地址数值排序，首个地址作为主地址。原系统没有受管初始化盘时，重装后才能通过平台换址。

Native Node 安装器将 `/home/vf-data/server` 只读挂载，将 VF 默认磁盘目录 `/home/vf-data/disk` 按原权限挂载。VF 宿主机上仍使用旧服务单元的 Node 需要用新版安装器刷新单元，仅替换 Node 二进制不会更新这两个挂载。

Node 执行准入、PVE 异步提交、本地计划授权及状态目录备份契约见 [Node 执行与离线计划](node-execution.md)。对象端点 `max_concurrent` 按每 Host 生效。备份计划页面区分“待下发”和“已生效”；Host 离线时保存或禁用计划不表示旧授权已经撤销。

Native 自动开机由 Node 管理本次 kernel boot 的持久队列。首次发现候选时按稳定 UUID 排序，分配从 1 开始的递增序号；序号不改变 ServerID。
并发启动窗口数为 `max(1, min(4, 可用逻辑 CPU 数 / 8))`，整数除法；相邻启动至少间隔 5 秒，每次启动调用返回后保留 30 秒窗口，每台启动调用最多两分钟。
窗口用于减少 Guest 同时启动的突发负载，不检测 Guest 就绪，也不保证 CPU 使用率上限。恢复 Host 策略单独限时两分钟，整批队列没有两分钟总期限。
队列及逐项结果保存在 Node 状态目录的 `host.json`，失败详情同时写入 Node 日志。同一 boot 内重启 Node，已完成或失败的项目不重放；执行中断的项目记为 `uncertain`，仅继续尚未开始的项目。
新的 Host boot 创建新队列。管理员已受理的实例操作优先于尚未开始的自动开机；正在自动启动的同一实例拒绝并发写入。单台失败继续处理后续实例。

释放 IP/NIC 必须先确认原 Host 撤权，再让地址进入可分配集合；Guest 初始化网络保留。旧 Host 失联时，释放任务及地址占用保留。
待撤权占用保存原 Host 和撤权边界的策略代次；Panel 启动后复用 Host 策略任务清理。
只有更高代次完整策略的成功回执解除占用，旧回执无效。清理明确失败后，修复原因并通过既有防火墙 rollout 下发新策略，也可完成撤权。
Panel 与 Node 应配套更新；旧释放任务若缺少撤权证据不会被新 Panel 直接结案。新 `host.json` 增加启动队列字段，旧严格解码版本不能读取，不应直接降级 Node。

管理员/operator 批量关机每台先正常关闭，等待 180 秒后仍运行则强制停止。Native 另留一分钟完成强制停止与状态确认；PVE 由原生 shutdown 的 `forceStop=1, timeout=180` 执行，HA 对象仍由 PVE HA 管理。用户关机和单实例正常关机不强制停止：Native 两分钟后报告超时，PVE 沿用正常关机参数。每台独立计时，排队时间不计入等待期限。

Native Host 停机由 `virtoka-node-guests.service` 执行：先停止 Node 接收任务，再向本机所有 libvirt Guest（包括未设置 onboot 或未纳管的 Guest）下发正常关机。每台下发完成后独立等待 180 秒，到期仍未停止才强停；每 Host 最多 32 个短时 libvirt 调用，等待不占名额，单台失败继续其他 Guest 并写日志。libvirt 与网络在处理期间保持可用；整批没有总超时。PVE Host 停机继续使用其原生 stopall/HA 策略。

Panel 批量关机保留调度调用限额，Native Node 持久受理后即返回，Guest 等待交给 Node 后台执行，不占 Panel 调度调用或 Node 普通后台任务名额。相同实例的操作互斥保持，Node 停止时取消并回收等待；重启后按持久派发记录只读核对结果。

PVE HA 会把普通 shutdown 转成超时强停。纯正常关机只对确认未由 HA 管理的 Guest 提交；HA 接管或读取不到明确状态时返回 `capability_missing`。管理员批量关机仍可由 HA 执行，用户关机不会静默进入这一路径。

Native 初始化会安装并启用该服务，同时覆盖 `libvirt-guests.service` 的 ExecStop，避免先挂起 Guest；保留其启动行为。既有 Native Host 更新二进制后需执行 `virtoka-node-cli init`，使新服务生效。普通 Node 重启、升级不关闭 Guest；卸载先解除服务的 ExecStop，再停用并删除服务及 vendor drop-in。物理 Host 断电不经过这套流程。

参考：[PVE stopall](https://pve.proxmox.com/pve-docs/pvenode.1.html)、[QEMU API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm)。

- Native Host 页面展示 security driver、cgroup、QEMU 用户、KVM、存储和网络等具体探测结果。平台创建
  VM 时若配置应用或读回不符合要求，本次 Operation 失败并保留具体错误；接管旧 VM 时按不兼容配置项
  决定可管理范围，不在数据库中手工改写抽象等级。
- `UsageReadiness=blocked` 时先核对每张计入套餐额度 NIC 的真实 topology、MeterSource 与方向校准，再执行
  baseline Operation。已激活 Server 的计量失效会停止新的 quota 判定。已生效限制由
  Node 保持到 source/cycle 结束。
- Group 进入 `owner_unavailable` 后，不代替用户修改历史委派。先恢复或确认一个 active Membership，
  再由平台管理员任命 owner；恢复动作、actor 和 generation 必须写 Audit。
- Node 因 `AppliedHostState` checksum/读回失败而未 READY 时，保持 onboot VM 停止，核对 journal、当前
  内核 NIC 策略和最后提交的摘要。修复或显式重新应用同一 revision 后再启动，禁止临时清空
  firewall 让服务先起来。
- 管理员发布的 Host 默认、安全/QoS 变更对用户无确认步骤；它们仍必须形成 typed change plan、
  Operation 和 Audit。用户端只看 committed 的基础资源、产品权益和 allowed actions。
- BackupPolicy 必须明确选择 `fail` 或 `allow_crash_consistent`。Guest Agent/freeze/thaw 异常按真实 attempt
  处理；不能为了产出备份而静默降低一致性，thaw 失败按 critical health incident 处理。
- `held` Server 不生成自动备份、保留策略删除或备份健康检查。容量不足时本轮自动备份整体回滚，
  不留下没有 Backup 记录的 Operation 或 Server 锁。
- `held` 只冻结单实例的 Panel 新业务入口，不撤销已受理 Operation 或 Node 本地授权。
  onboot、救援到期关机和既有安全策略继续生效；维护时需要保持实例关机，应另行管理其 onboot 配置。
  Host `maintenance` 和平台维护模式有各自作用范围，计划维护公告不自动设置任何冻结状态。
- Provider 任务查询失败会保留原执行 phase、task ref 和资源锁，并暴露 `provider_task_unavailable`；
  查询恢复后继续收敛。PVE 新建实例在 clone 阶段带有绑定原 Operation 和 input digest 的临时回执，
  Node 丢失 task ref 时仅在回执匹配且 clone 锁已解除后恢复。旧实例没有该回执时保持 uncertain，
  不按 VMID 猜测归属或再次 clone。Native 按原域、卷和配置归属读回，不重复创建。

## PVE 与 Native 之间的冷迁移

PVE QEMU 与 Native QEMU 之间只支持同架构冷迁移。提交前必须有新鲜的 stopped 观测，并证明镜像是使用
NoCloud 与 Guest Agent 的 generalized Linux、磁盘/CPU/machine/firmware 属于 portable ABI、目标 Host
具有足够容量及直达 DataTransfer 能力。PVE 与 Native 之间不支持在线迁移和 LXC 迁移。

默认地址流程如下：

1. 保留原 NIC ID、MAC、设备槽位和计量归属；
2. 从目标 Host 已绑定、active、允许迁移并启用 anti-spoof 的 Network 中，按 Network kind、
   `counts_toward_allowance` 和 metering 属性匹配网络。原 IPv4 需要足够的同类型地址，普通 IPv6
   优先匹配同长度前缀，无可用地址时留空。仅有 IPv6 的网卡可能失去全部地址，套餐保持不变；
3. 提交事务使用随机分配预留新地址，防止长时间传输完成后才发现地址耗尽；原地址继续 active；
4. 目标 Provider 用新地址生成 PVE `ipconfigN` 或 Native seed。目标启动、新鲜 inventory、Binding 和
   宿主机网络策略全部确认后，事务激活新租约、释放旧租约并以同一 NIC 开始新 Meter boundary；
5. 只有管理员显式勾选“保留当前 IP”时才提交 `preserve_ip=true`；目标地址池不能合法承载原地址时，
   操作在任何 Provider 写入前失败。

目标确认前不删除源磁盘和源配置。结果不明时保留两端事实并进入 uncertain，禁止自动让源、目标同时上线。

连接中断时，DataTransfer 使用已提交的偏移继续传输。源文件缺失、不可读或短于清单时，Node 结束该次传输，迁移任务记录源文件错误，保留两端供核对。

已结束迁移的临时文件清理由现有 DataTransfer cleanup worker 负责，独立记录在 `migration_artifact_cleanups`。失败保留 `last_error_code`、重试次数及下次时间，在原 Task 标记“待处理”，执行步骤报告实例、迁移任务和未确认清理的 Host；持续失败继续重试，不重复通知。成功填写 `completed_at` 并移除清理问题标签。首次失败及恢复各产生一个可订阅的 Webhook 事件，不发送租户邮件。清理失败不改变迁移结果、不占用 VM，也不要求人工选择保留哪一端。Node 只删除固定 PVE spool 或 Native 按操作标识生成、独立命名的 `.seed` 传输副本，不读取当前 VM revision，不删除附着的 `.iso`、实际磁盘或固件。传输 journal 和 spool 的生命周期不同：前者在协调器提交该次传输后可清理，后者必须等迁移 Operation 结束。
流量账本始终按稳定 NIC/接口槽位衔接，不以迁移前后的 IP 作为计量主键。

## mTLS 控制证书轮换

Host leaf 证书和 Panel server leaf 证书使用 30 天续期窗口、6 小时扫描周期。Host 轮换流程固定为：

1. 通过 active control lane 请求 Node 生成/复用 durable pending Ed25519 key 与 CSR；
2. Panel 校验 CSR 的 HostID URI 和签名，签发并持久化公开 pending 证书；
3. Node 校验证书 CA、HostID、key fingerprint 后原子替换 identity bundle，并由本机 systemd restart；
4. Panel 看到 exact pending fingerprint 建立 control lane 后，事务切换 active、吊销旧证书并追加 Audit；
5. Panel 断开所有旧 lane，新 active 身份重新连接。

任何一步失败都保留 active + 至多一个 pending；重试复用同一 CSR/证书。正常自动续期不得使用 SSH；只有 leaf 已过期、丢失或损坏时，才能由管理员使用有权 API token 或近期认证浏览器会话发起下述显式 repair。不得把 pending 私钥写入 Panel、不得在未观察新指纹回连时提前吊销旧证书。Panel server leaf 续签保留本机 server key并原子替换证书，新 TLS handshake 自动读取新文件。CA 接近到期必须安排显式 re-anchor；leaf worker不自动更换 CA。

若长期离线使 Host leaf 已过期，TLS 必须继续拒绝该证书；Node 仍启动本地 Meter、journal reconciliation 与已授权 DataTransfer，并持续有界重连。此时 Host 保持 stale，不能通过放宽证书校验或切换 HTTP 恢复业务控制。

有入站 SSH 时，管理员使用有权 API token 或近期认证浏览器会话调用 `POST /api/v1/hosts/{hostID}/control-identity-repairs`，在同一
HTTPS 请求中提交一次性 root password 或 Ed25519 private key。Panel 固定使用已确认 host key，运行签名
installer 的 `repair-control` 窄模式。

没有入站 SSH、但管理员仍能操作 Host 控制台时，在 Host 详情开启“控制证书修复”配对，然后执行：

```bash
sudo virtoka-node-cli pairing repair --panel-origin https://panel.example.com
```

`pairing repair` 遇到自签名、主机名不匹配或过期的 Panel HTTPS 证书时，交互终端会显示
地址、验证错误和 SHA-256 指纹，询问是否信任。输入 `y` 或 `yes` 后仅在本次配对中信任这张证书；
直接回车或拒绝则中止，非交互输入仍拒绝无效证书。该例外不写入系统信任库，不改变 control CA 或 mTLS 校验。

手动安装的 Node 已保存 Panel origin，可以省略 `--panel-origin`。命令从 stdin 读取 code，在本机生成或复用
repair key，因而控制证书过期、丢失或损坏时都不依赖旧 leaf；它安装同一 control CA 下的新证书、重启
service，并要求 Panel 观察 exact pending fingerprint 回连后才切换数据库 active 指纹。两种修复都不升级
release、不要求 PVE/libvirt 可用、不修改 journal/Meter SQLite；CA re-anchor、profile 变化或 installation ID
变化必须使用独立流程。

## SSH maintenance identity 轮换

1. Manager 生成新的 per-Host Ed25519 key pair，私钥用 credential keyring 加密。
2. 通过旧 identity 把新 public key 加入同一 forced-command allowlist，短期并存。
3. 用新 key 完成固定 SSH `restart` 身份握手；业务 hello 继续由 mTLS control lane 验证。
4. 在数据库事务中切换 active identity。
5. 使用新 identity 删除旧 public key，再删除旧私钥密文。

任一步结果不明时进入 `rotation_pending`，保留两把 key 并禁止猜测成功。管理员从 Host 详情查询并继续或显式回退。

## SSH host key 变化与节点重装

host key 不匹配时立即阻断所有控制操作。节点重装流程：

1. 开启维护模式，确认无 active Operation、迁移/备份和未 ACK Meter outbox；
2. 保留 Host/Server/Binding/Usage 历史，不删除归属；
3. 通过带外渠道确认新 host key，进入 `host_key_change_pending`；
4. 重新执行 Enrollment，生成新的 installation ID 和 per-Host identity；
5. 对账后显式 rebind/adopt 仍存在且后端引用可精确读回的对象；Native 同时验证 metadata；
6. 无法确认旧计量终值的 interval 标记 incomplete。

系统不能因为 address 相同自动接受新 key，也不能用旧 installation ID 的 outbox sequence 续接新节点。

## Host 移除

Host 无实例占用时可直接移除，无需手动开启维护模式。关机实例、创建或迁移中的目标预留，以及尚未清理的迁移源实例仍算占用。

受理移除时，Panel 原子检查实例占用并冻结新部署，终止该 Host 的其他任务。Node 关闭业务入口、停止后台工作后归档状态，删除控制证书、服务和管理密钥；计量未确认记录随归档保留，不阻塞卸载。

节点清理成功后，Panel 在同一事务中吊销身份、释放无实例归属的 IP 和网段分配、清理网桥映射，退役所属网络、存储登记和当前备份仓库，并标记 Host 与内部 Source 为 removed。迁移到其他 Host 的实例保留其地址。宿主机上的网桥、镜像和备份文件不因解除管理而删除。

历史 Host、备份、计量和审计记录保留。尚未取得终值的计量源标记 incomplete，不伪造完整用量。

Host 保存 Native machine-id 或 PVE 集群和节点身份，facts 只保存观测数据。机器身份仅在未移除的 Host 之间唯一；移除事务提交后释放占用。同一机器可重新接入为新的 Host，Node 安装器生成新的 installation ID，正常移除后无需手动 reset。

## 后端部署验收

PVE 正式验收在 PVE 9 Host 上核对 API schema、拓扑、实例和资源清单、配置读取与指标，并保留对应版本的验收记录。

Native 验收使用真实 `qemu:///system`、专用 StorageLocation 和网桥。验收范围包括发现与清单、实例开通、Node 重启后的对账、磁盘扩容、开关机和销毁后的资源回收。

## 计量缺口处理

### 已支持计量点

| Provider/Server NIC | Host 计量接口 | Host counter 到 Server 方向 | 可计入额度条件 |
| --- | --- | --- | --- |
| PVE QEMU virtio/e1000 | 该 NIC 对应的 Linux TAP | Host `RX` = Server `egress`；Host `TX` = Server `ingress` | root network namespace、Linux bridge、`ARPHRD_ETHER`、接口 kind/MAC 精确匹配 |
| PVE LXC veth | Host 侧 veth peer | Host `RX` = Server `egress`；Host `TX` = Server `ingress` | root network namespace、Linux bridge、peer 关系和 MAC 精确匹配 |
| Native QEMU libvirt NIC | libvirt domain XML 对应的 Linux TAP | Host `RX` = Server `egress`；Host `TX` = Server `ingress` | root network namespace、Linux bridge、domain UUID/NIC identity 精确匹配 |

三种映射读取 rtnetlink `IFLA_STATS64`/`rtnl_link_stats64` 的 Host 累计 `RX/TX`，并在 Node 边界一次性映射为 Server `egress/ingress`；进入 MeterSource 后不再使用 RX/TX 命名。内核 offload 不改变累计字节的上述归属，但 OVS、macvtap、非 bridge、非 root namespace、未知接口类型或无法固定接口身份的组合尚未校准，必须返回 Meter capability missing，不能猜测。Network 的 `counts_toward_allowance` 只决定流量是否消耗套餐额度，不决定是否采集。

发布前在目标 Host 用实际流量核对 PVE/libvirt 接口映射，保存接口拓扑与双向字节差值，并核对累计字节的单调性。

以下情况记录在计量源或 Host 的诊断信息中：

- Meter outbox sequence 缺失、SQLite/checksum 损坏或达到硬上限；
- Host clock 超过允许偏差；
- interface/epoch 重建时没有旧 counter terminal boundary；
- Host 断电、外部迁移或外部删除导致映射/终值不明；
- Manager ACK watermark 与 Node outbox 无法对账；
- MeterSource 未完成真实方向/字节语义校准。

常规拉取只校验新记录。ACK 水位分歧、完整性告警或序列校验失败会触发已入账记录核对。需要手动核对时，向 `POST /api/v1/hosts/{hostID}/refresh` 提交 `{"meter_audit":true}`。

`virtoka-node-cli init` 遇到旧格式时会重建本机 Meter 库。旧采样、待确认记录和本地额度状态随之清除，序列从 1 开始。重建适用于新接入的计量身份，已有 Panel 账本按原 installation 和序列识别记录。

排障时保存 Node Meter SQLite 与 Panel Usage 备份，并核对 installation、boot、epoch 和 sequence。Panel 等待可回放的前缀入账，使用同一 epoch 中可核实的累计读数差值计算用量，跳过缺少可用读数的区间。

在实例「统计 → 用量」查看已结算周期和计量证据。用量周期汇总和诊断证据通过 [Usage API](api.md#usageaudit-与设置) 导出。

## Node 配额状态

Node 只读取当前 Meter quota v2 格式。NIC 执行配置独立保存，实例重启、网卡增删和速率变更不重置当前周期用量。

v2 在执行限速、断网或解除限制前，先持久化 `pending_effect`；Provider 成功后再提交确认状态并清除待确认项。Provider 已成功但本地提交失败时，状态报告 `quota_enforcement_pending` 或 `meter_store_unavailable`，重启和跨周期后按当前周期目标重新核验、施加或解除，不能将未确认动作当作从未施加而跳过解除。

Native 的 `applied-host.json` 保存策略摘要、基础策略文件编号和各网卡的租户防火墙版本。更新基础策略时，Node 先将内容写入未使用的 `applied-nics-1.json` 或 `applied-nics-2.json`，同步到磁盘后再原子替换 `applied-host.json`。恢复时只使用它指向的文件，并校验摘要。备份和恢复须保留同一时点的整组文件。切换到分文件格式后，旧 Node 无法读取，回滚需配套恢复升级前的状态并重新核对策略。

单独更新租户规则只写 `applied-host.json`，清空规则仍保留版本号，避免较早的绑定快照恢复已删除的规则。Node 将当前配额叠加到有效策略后再写入内核。解除配额只移除配额效果，保留独立的限速和断网规则。

升级前让旧 Panel 完成所有仅引用交付配置修订、没有 `delivery` 快照的创建任务。创建实例、Native 接管和套餐查询不再使用 `profile_revision_id`。创建请求改传目标宿主机、实例类型、镜像、存储和网络，由宿主机确定来源及可用区。WHMCS 商品映射仍使用已发布的交付配置。

升级涉及租户防火墙时，先检查以下两项。

- **Panel** 下发租户规则的任务必须用 `tenant_nic_id` 指定网卡。升级前让旧 Panel 完成缺少该字段的任务。
- **Node** 若基础策略带有租户规则版本，`tenant_firewalls` 中必须有同一网卡且版本不低于该值的记录，否则 Node 拒绝加载快照。快照缺少记录或版本落后时，先用支持独立保存租户规则的版本下发更高代次的完整宿主机策略，确认快照符合要求后再升级。重发相同代次不会重写快照。

Host 汇总使用滚动近 30 天窗口，原始用量保留期 `usage_raw_retention_days` 最少为 35 天、最多为
365 天。
已删除的原始 counter 不会由日压缩反推或按比例估算，缺少起点的统计只展示已知差值及不完整状态。

`mail_render_failed` 的失败投递可以没有标题和正文；该记录只表示渲染失败，不可发送。
此类失败可在通知投递结果 中查询。修正模板后发布新的通知版本会创建新的投递；旧失败事实保留。

销毁实例时，已生效区间截止于销毁时间，尚未生效区间保留为显式取消的空区间。未来 Owner 不再因已删除实例的计划转移而无法关闭账号，未结算用量仍阻止关闭。

恢复 Node 状态应使用一致的 Node state 和 Meter SQLite 备份；计量缺口按计量缺口处理流程审计，禁止补零。

## Operation 结果不明


gRPC control lane 断开、Panel/Node 重启或 Provider 返回不完整结果时：

1. 保持 Operation/typed resource lock；
2. 使用同 Operation ID、input digest、Binding generation 查询 Node journal；
3. 再查询 Provider task ref、精确后端引用和配置读回；Native 同时验证 metadata/incarnation；
4. 能证明终态时条件更新；
5. 执行或资源归属仍不能证明时保留 `uncertain`；普通动作确认执行已经结束后，可用结果未确认的失败终态释放占用。仅有资源归属等专用恢复入口的操作接受 evidence、reason 和 resolve。

改密不能通过读回密码证明结果。Agent 已应用时立即可用；初始化通道已保存可执行的新密码时报告待停开机应用；两者都无法确认且执行已结束时，以结果未确认失败收尾，释放占用并允许新的改密。不会自动重投旧密码，也不把未知结果标成成功。初始化通道不可用的导入实例不能承诺重启会生效；`resolve-not-executed` 仅适用于原 Node journal 明确不存在操作。

电源操作缺失 task ref 时，Node 先核验本地执行器、PVE worker、待执行重启和配置锁。
启动/关机已达到目标状态可自动对账；重启结果不能仅凭实例正在运行来判断。
管理员可在任务详情“核验并解除操作阻塞”中填写原因、勾选确认，结束已停止但结果未知的电源操作。
原结果保持 `execution_result_unknown`；新鲜实例状态与平台锁释放在同一事务内提交。

PVE 配置锁在“实例详情 → 更多操作 → 解除 PVE 配置锁”中处理，QEMU 和 LXC 都经所在 Host 的 Node 执行。
弹窗显示当前锁和执行证据；必须填写原因、勾选确认后才能解锁，重新核验会取消勾选。
Node 在配置 flock 内核验 digest、锁类型、活动 worker 和待执行重启；变化时拒绝，原业务任务和平台锁保持。
无须给 Panel 提供宿主机 shell，也不通过版本号决定可用性。

Native destroy 中断后，Node 仅续做原意图中固定磁盘集合的删除，仍被其他 domain 使用的磁盘不删除。
PVE 配置缺失或本次磁盘枚举为空不证明清理完成，缺失 task ref 的删除继续保留 `uncertain` 和资源记录。
不得重放未知结果的电源动作、reinstall/network/storage 操作，也不得扩大清理范围。
迁移保留副本的删除结果不明时，重新确认“结束迁移”会沿用原 cleanup Operation 和锁，
记录确认人的 Audit，并递增一次性重试序号。操作保持 `uncertain`，以 `source_cleanup_confirmed`
表示已授权再次核验和删除；Node 持久消费该序号，同一序号或迟到序号的投递只返回已有结果。

## Panel 更新

管理员在“系统维护 → 软件更新”选择正式版或预发布版。Panel HTTP 进程只保存指定目标版本和预期当前版本的请求；`virtoka-update.path` 触发 root oneshot，运行固定路径
`/opt/virtoka/updater/current update execute`。该 root updater 不跟随 Panel `current` 软链；只有更新完成清理时
才滚动为候选版本，并只保留 current/previous 两份。`install.sh` 只负责首次安装、同一 release 的
`--overwrite` 修复和卸载，不提供新版本升级入口。

执行器从固定官方 release feed 下载目标 archive。Feed metadata 只参与发现；候选包必须继续通过已安装
release trust、签名 manifest、SemVer 升级顺序、digest 和 schema 校验。更新事务保存在
`/var/lib/virtoka-update/state`；候选位于独立 root-owned 根目录，路径只由 root 执行器从签名 identity
派生，浏览器不能提供路径。Panel 不在更新事务内创建数据库备份；管理员按“备份”章节维护独立备份，更新
确认窗只提醒该责任，不采集或验证没有事实依据的“已备份”状态。

更新 state 目录为 `root:virtoka 0750`，事务文件为 `root:virtoka 0640`。Panel 可读取同一
事务以检查忙碌状态或请求恢复，只有 root updater 能改写。完成后先删除事务并同步目录，再删除提交请求；
清理中断仍由原请求触发续做。
流程为：

1. 拒绝新写 Operation，等待危险 Operation terminal/人工确认；
2. 准备 Panel/Web immutable slot，并停止旧 Panel；
3. 候选 Panel 二进制使用数据库 owner 执行 pending schema migration 和 runtime-role grant；成功后才切换
   Panel `current` 并启动候选服务；候选 Panel 必须完成数据库、HTTP、Node control、update control 和核心后台
   服务启动，并向 systemd 发出 readiness，不能用进程成功 fork 冒充可用；
4. 新 Panel readiness 成功后提交 Panel 事务并退出维护；
5. 后台为每台已接入 Host 建立 Node 更新任务。单次传输必须完整结束后才探测并激活该 Node；任务最多重试
   三次，最终失败保留在 Node 更新记录，不影响 Panel 或其他 Node。

管理页的“恢复更新”重新提交同一个持久化 Panel 更新事务。schema migration 开始后只允许继续候选版本。
迁移命令返回失败时，root updater 保存错误、候选包和事务，状态转为待恢复。排除原因后继续同一个事务。
若更新进程中断且请求仍在，systemd 可以续跑该事务。

Panel 无法启动时，root 可直接运行固定 updater，继续磁盘上保留的同一更新事务；恢复过程中再次中断也可重试：

```bash
sudo /opt/virtoka/updater/current update execute --config /etc/virtoka/virtoka.toml
```

该命令不需要 HTTP 服务或新的提交请求，不选择新候选。事务与状态不一致时拒绝执行；恢复仍失败时返回非零并保留恢复事实。

## VM 备份空间

VM 的手工备份和定时计划均选择一个备份空间。空间配置决定使用 PVE 存储、Native 目录或挂载路径、远端对象端点或 PBS；本地与远端不使用不同的计划或生命周期。

PVE 使用已配置且允许 `backup` 内容的 storage。Native 使用管理员注册并经 Node 验证的 StorageLocation；NFS/CIFS 等共享路径先由宿主机挂载，再注册到平台。备份可与 VM 磁盘共用文件系统，Node 合并计算临时副本和归档所需容量。空间的挂载身份改变时操作失败，不能改写挂载点下面的本地目录。空间只在具备相应访问能力的 Host 上可选，相同路径不代表跨 Host 共享数据。

已有备份固定使用创建时的空间配置；修改空间配置影响之后创建的备份，不重定向旧备份的恢复或删除。

定时备份覆盖运行、暂停和正常关机的实例；held 与业务暂停仍按原策略阻止调度。Native 关机备份使用完整备份，不选择在线 checkpoint。

备份、恢复及镜像数据处理由 Node 后台执行，RPC 断开不取消已经受理的工作。数据处理不设固定 30 分钟总时限，保留协议连接/I/O 超时和 Node 关闭取消；Provider 任务状态查询仍有短时限。镜像删除也按同一受理与后台执行边界处理，排队受理后重启可继续调度。

Node 临时目录回收失败会形成 Host 级“清理宿主机临时文件”待处理 Task，详情保留 Host 标识及首次错误路径，Node 日志包含后续回收错误。故障期间不重复创建任务；某个目录无法处理不阻止其他目录回收。Node 确认恢复后自动解除待处理，成功的原业务任务不改写为失败。

PVE 模板和 ISO 导入的源文件同时承担内容摘要与大小的对账证据，保留到 Node 成功或失败终态持久化之后。工作区回收只删除终态导入 journal 对应的精确源文件，不清理活动导入或迁移文件。Panel 尚未收到完成结果时，仍可从 Node journal 读取终态；临时文件回收失败不重放导入，也不改写该结果。

容量预检只在创建备份前执行，完成收尾和重启对账不会再要求预留一份备份容量。VM 备份上传失败时以失败任务结束，不无限重投；Node 尝试删除本次上传的精确对象，清理失败使用 `backup_publish_cleanup_failed` 报告管理员，具体对象名记录在对应 Node 日志中。失败任务保留“待处理”，重新备份创建新任务。Node 在任务终态持久化后统一回收临时目录，不删除备份空间中的正式文件。

备份校验无法读取空间时任务失败，保留上次已知备份健康状态，不把网络故障写成文件损坏或丢失。后续按计划重新检查，也可重新发起检查。

## 备份

一致性备份必须包含：

- PostgreSQL custom-format dump，包括 active/uncertain Operation、outbox、Timescale hypertable 与 incomplete Usage；
- 匹配的发布版本和摘要、schema version 和 update/trust state；
- 完整 credential keyring；
- 单一启动 TOML、Web TLS 和完整 Node control CA/server identity；
- restore manifest 与 checksum。

archive 离开 root-only staging 前，必须用不存于 archive 或平台数据库的外部 recipient/KMS key 加密。Node 未完成 journal 和未 ACK Meter outbox 不是可丢缓存，Panel 备份不能替代 Host 状态。

Panel 自身备份均为离线备份，要求停止 Panel 服务，以独占状态锁固定数据库、keyring 和控制身份。先确认没有 active updater，再使用外部保存的 age X25519 recipient 创建备份。本地模式与远端模式独立选择，不能同时指定 `--output` 和 `--remote`，远端备份不依赖已保存的本地备份。

本地模式的 `--output` 必须是尚不存在的绝对路径；成功后保留加密归档、必需的 `.sha256` 和 `.receipt.json`。以下子 shell 在备份成功或失败后都尝试恢复服务，并保留失败退出码：

```bash
(
  set -e
  sudo systemctl stop virtoka.service
  trap 'status=$?; trap - EXIT; sudo systemctl start virtoka.service || exit 1; exit "$status"' EXIT
  sudo /usr/local/bin/virtoka backup \
    --config /etc/virtoka/virtoka.toml \
    --output /srv/virtoka-backup/control-plane-2026-08-06.tar.age \
    --recipient 'age1...'
)
```

远端模式使用独立的 rclone 配置文件和 `remote:path` 目标目录。先在 Panel 机器安装 rclone，用 `rclone --config /etc/virtoka/backup-rclone.conf config` 配置目标，再将配置文件权限设为 `0600`。配置及远端访问凭据由管理员单独保存，不从 VM 备份仓库读取，也不纳入 Panel 归档。该模式仅在系统临时目录生成归档；可通过 `TMPDIR` 选择有足够空间的临时目录。

```bash
(
  set -e
  sudo systemctl stop virtoka.service
  trap 'status=$?; trap - EXIT; sudo systemctl start virtoka.service || exit 1; exit "$status"' EXIT
  sudo /usr/local/bin/virtoka backup \
    --config /etc/virtoka/virtoka.toml \
    --remote 'backup:panel-backups' \
    --rclone-config /etc/virtoka/backup-rclone.conf \
    --recipient 'age1...' \
    --retry-upload
)
```

每次远端备份生成独立目录，上传加密归档、校验文件与回执；全部上传成功才返回 `created: true`，`archive` 为远端归档路径。默认不重试；启用 `--retry-upload` 后，失败只重试一次，复用同一临时归档。最终上传失败即本次备份失败，返回非零退出码，尝试删除本次远端目录，并清理本地临时文件。清理失败的错误包含残余路径，供管理员处理；没有无限后台重试或自动转为本地备份。进程被强制终止或机器断电时无法执行退出清理，管理员需清理临时目录中的 `virtoka-remote-backup-*` 残余。

恢复远端备份前，将返回路径所在目录的三个文件下载到同一本地目录，再使用下方的 `restore` 命令。Panel 当前不维护自身备份列表或“暂不可用”记录；CLI 输出是执行结果，不是持续可用性承诺。

## 恢复与接管

1. 确认旧 Panel 已停止，停止目标服务并确认没有 active updater。
2. 验证 archive manifest/checksum、release/schema/keyring 配对。
3. 创建空的 staging database，执行 TimescaleDB `pre_restore`/`post_restore`，导入 custom dump 并核对 PostgreSQL major、TimescaleDB、schema、Release 和 keyring。
4. 停止生产连接后将 staging database 切换为生产名称，并原子替换文件状态；以 restored epoch 和 maintenance 模式启动。
5. 启动 HTTP 与控制通道，使用恢复出的同一 control CA 接受 Node 主动重连，逐 Host 获取 controller lease，并轮换已有的 per-Host SSH maintenance identity。
6. 必需 Host 无法接管时保留 maintenance/read-only 服务；后台只对尚未确认的 Host 重试接管，不开放业务写 API 或业务调度。
7. 全部接管完成后，对 queued/running/uncertain Operation、lock、reservation、outbox 和 usage ACK 做 reconciliation，完成后开放业务写入。

服务停止后，以 archive 外部保存的 identity 恢复；覆盖当前新基线时必须显式给出 `--replace`：

```bash
sudo systemctl stop virtoka.service
sudo /usr/local/bin/virtoka restore \
  --archive /srv/virtoka-backup/control-plane-2026-08-06.tar.age \
  --identity /root/backup-age-identity.txt \
  --replace
sudo systemctl daemon-reload
sudo systemctl start virtoka.service
curl --fail --silent --show-error --insecure https://127.0.0.1:18006/health/ready
```

接管未完成时，systemd 服务可为 active，登录和读取仍可用，但 `/health/ready` 返回 503。Host 离线不会令整个 Panel 退出；恢复 Host 连通性后继续原接管，不必重启 Panel。

restore 先验证加密 archive checksum、archive manifest、逐文件 digest、PostgreSQL/TimescaleDB/schema、credential keyring、已签名 release 与 trust chain，再写入 root-owned restore journal。恢复始终导入 staging database；校验成功后才以确定的 database rename 切换生产库。备份配置中的所有恢复路径必须与显式目标完全一致，不做隐式改写。TimescaleDB 官方要求逻辑 dump 的源、目标 extension 使用同一精确版本；目标环境必须先从软件仓库安装 manifest 记录的版本，完成 restore 后再按官方升级路径更新，不能绕过版本拒绝。

恢复事务绑定完整 archive checksum，临时数据库及文件由该事务拥有。数据库切换后只向前完成文件切换
与清理，不单独回滚数据库。中断期间 Panel 拒绝启动；再次执行同一 archive 的显式 restore 命令续做，
另一个同 release 的备份也不能接管事务。完成文件清理和旧数据库删除后才移除 journal。

备份中的 control server leaf 如已过期或临近到期，在校验原 CA、证书签名和私钥后于 staging 内续签；
保留 CA 和身份，损坏或不匹配的证书仍拒绝恢复。

显式 schema 维护同样要求服务停止和 root-only owner credential；普通启动只检查版本：

```bash
sudo systemctl stop virtoka.service
sudo /usr/local/bin/virtoka database migrate \
  --config /etc/virtoka/virtoka.toml \
  --database-admin-user virtoka_admin \
  --database-admin-password-file /etc/virtoka/database-admin.password
sudo -u virtoka /usr/local/bin/virtoka database check \
  --config /etc/virtoka/virtoka.toml
sudo systemctl start virtoka.service
```

每月至少做一次空机 restore drill。记录：backup 创建起止和 archive digest、源 PostgreSQL major/TimescaleDB/release/schema/credential key version、恢复起止、数据库完整性、terminal Operation 未重放、Usage ACK watermark 未越过缺口、Host lease/identity takeover 结果、最老可恢复事实时间（RPO）和恢复写服务时间（RTO）。只复制目录或只验证 `pg_restore` 能解包不算演练。

这不是多 Panel HA。让另一台 Panel 连接同一 PostgreSQL，或复制 dump + keyring + control CA，都不能在没有外部共识时被密码学区分；接管必须依赖旧 Panel 停止与 Host identity/lease 轮换。

## 卸载

根脚本提供独立 Panel/Node uninstall 子命令。Panel 默认只停服务并保留 state；仍有 enrolled Host 时必须先备份并显式确认 orphan 风险。删除 PostgreSQL database/roles、keyring、Node journal 或 Meter SQLite 必须使用额外 destructive flag，并逐项报告不可恢复影响。

## 事故记录

人工 resolve、host key/identity 变化、用量结算、update repair、restore takeover、Provider/Host remove 和 retention 修改必须写 Audit。记录事实、证据、actor 和结果，不把 secret、原始 backend payload 或无界日志写入 Audit。

## 发布计划维护

在 `/admin/notices` 选择维护类型创建公告，选择 Host 或实例并预览受影响对象，发布后检查用户合并邮件投递。时间、范围和进展更新生成新版本；完成/取消后撤下活动提示。维护超时仍显示未完成，公告不代替实际恢复核验。禁用或缺少邮件驱动显示未发送，失败使用现有队列重试。Owner 转移和 Host 放置变化后的受众处理详见 [计划维护](maintenance.md)。使用 token 自动化时遵守 [API 自动化接入](api-automation.md)，无需浏览器二次确认。
