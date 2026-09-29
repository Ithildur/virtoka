# PVE 兼容性

## 原则

PVE 9.x 是正式兼容基线，AMD64 与 ARM64 共用 Node 侧 PVE Driver。PVE 8.x 不属于兼容性承诺和 release 验收范围；Driver 不主动拒绝 PVE 8.x，现有可探测能力仍按相同路径运行。PVE/ARM64 与 PVE/AMD64 都属于稳定 Enrollment 层级，但 release 中是否包含对应 artifact 由构建矩阵显式决定；Guest 能力仍由本机 PVE API schema、cluster/topology 和具体 endpoint capability 决定，不使用版本号或架构猜测命令，不保留 HTTP API token 路径。

PVE Host 必须完成独立的 `pve` profile Node Enrollment 和专属 mTLS 控制证书验证；默认路径还要求 SSH host key 确认，无入站 SSH 时使用手动配对。未安装 Node、控制身份不匹配或 Driver probe 失败时，Provider 明确不可管理，不显示手工 token 入口。

Node release 内置 PVE Driver 的静态 capability 上限；Daemon 首次启动和重启不调用 `pvesh`。周期性 Provider probe 才验证本机 schema、topology、quorum 和 endpoint，并返回当前可用子集。PVE API 暂时不可用只使 Provider degraded/stale，不终止 Node、Meter 或本地 Operation reconciliation。

## 固定调用边界

- 普通操作只调用本机 `pvesh --noproxy` 固定 API path；
- argv 由 Driver 构造，不接受用户 method/path/argv/environment；
- 成功结果只解析 JSON，不从人类可读 stdout/stderr 猜状态；
- PVE HTML、stderr 和 raw response 只做有界脱敏诊断；
- Guest Agent password 与初始密码等 protected secret 只经过 allowlist stdin/fd adapter，不进入
  argv、environment、durable dispatch 或 Node journal；
- 不调用 `qm`、`pct`，不直接操作 `/etc/pve`、QEMU process、tap、disk 或 libvirt；
- `--noproxy` 防止 pvesh 自动经 cluster SSH 转到未固定身份的节点。

## Host、Source 与 topology

每个 PVE node 都作为独立 Host 接入，并拥有一对一的内部 Source。`cluster identity` 使用本机
`/etc/pve/pve-root-ca.pem` 证书 DER 的 SHA-256 指纹；集群内各 node 共享该 CA，standalone node 使用
带 `standalone:` 前缀的独立 CA 指纹。它只用于确认多个 Source 是否属于同一 PVE cluster，以及协调
VMID 分配和节点间迁移；
不形成产品资源、导航层级或公开 CRUD API。

以下情况进入 `topology_conflict`，不自动移动 Host/Binding：

- standalone 后来加入 cluster；
- cluster node 被移除、重名或复用；
- 同一物理 node 被重复接入不同 Source；
- 已接入 Host 报告的 cluster identity 或 node name 发生变化；
- placement node 未注册或 host key/installation ID 不匹配。

无 quorum、HA 锁冲突或 placement 不明时只允许安全读取，并返回 `provider_unavailable`。

## Capability 探测矩阵

PVE 9 fixture 必须从本地 API schema/probe 覆盖：

| 领域 | 必须探测 | 不可用语义 |
| --- | --- | --- |
| Host/Source | version、cluster identity、quorum/standalone、nodes | Provider unavailable/topology conflict |
| Inventory | cluster resources、QEMU/LXC list/config/status | capability missing 或 malformed response |
| Storage | storage list/status/content、content type、QEMU/LXC resize | capability missing |
| Network | typed bridge/bond/VLAN read/write/apply | capability missing |
| Lifecycle | create/clone/start/shutdown/stop/reboot/destroy | capability missing |
| Configuration unlock | Node 本地固定适配器探测 config flock/write、worker 查询；执行前校验 digest 和锁 | capability missing/config changed；活动 worker 或待执行重启拒绝 |
| Config | digest、pending、locks、typed config update | capability missing/config changed |
| Migration | target nodes、HA/quorum、storage/network flags、task | capability missing/provider unavailable |
| Media | 签名 Catalog 副本的 download/import/template/ISO/LXC content | capability missing |
| Backup | vzdump list/create/restore/task | capability missing |
| Console | QEMU VNC、QEMU `termproxy`（串口）、LXC terminal proxy | capability missing |
| Metrics | node/QEMU/LXC RRD for charts only | capability missing |
| Meter | verified tap/veth mapping and host counter access | not counted toward an allowance until calibrated |

探测边界分为核心事实和可选能力。Provider identity、topology、inventory 基线、Guest family 与 Server 当前定位属于核心事实，异常响应必须使对应 probe/Operation 失败，不能扫描其它命令兜底。CPU 型号目录、Datacenter firewall、密码重置 adapter、Meter、镜像检查和迁移 adapter 属于彼此独立的可选能力；endpoint 缺失、权限拒绝、Schema 不兼容或运行时失败只移除依赖它的 capability，并在后续 probe 自动重试，不得把 Daemon、库存及其它虚拟机操作标记为不可用。

PVE 的 `network.write` 还要求管理员已经启用 Datacenter firewall，且当前 QEMU/LXC guest firewall options 与 `ipfilter-netN` endpoint 完整可用。平台不会替管理员切换集群级防火墙；条件不满足时收窄 capability 并拒绝新建 VPS。平台创建的 NIC 必须启用 firewall，Guest options 固定启用 MAC/IP filter，并把每张 NIC 的已分配 IPv4/IPv6 精确写入保留的 `ipfilter-netN`。普通入站/出站策略保持 `ACCEPT`，防伪造基线不冒充用户防火墙规则，也不改写其它自定义 ipset。

新增、换址、释放和删除网卡时，Node 先核对停机状态及设备身份，再按当前 Guest 的 `netN` 更新并读回
对应的 `ipfilter-netN`。LXC 同时移除失效的静态地址和网关。重绑定与迁移要求网卡的 firewall 开关与
原记录一致。系统级紧急封禁使用独立的宿主机网桥规则。

## JSON 兼容

PVE endpoint 的标量可能在不同 endpoint/版本中使用 JSON number、decimal string、boolean-like `0/1` 或缺省。每个 typed DTO 只对该字段声明实际接受的有限形状，并在边界规范化；不能把整份响应先解码成 `map[string]any` 再猜。

例如 console port 只能接受范围合法的 JSON number 或十进制 string，最终转换为受限整数；其它字符串、浮点小数和溢出返回 malformed provider response。类似规则必须按字段实现和测试，不能建立“任何值转字符串”的全局兜底。

## Server identity

PVE guest 不写平台所有权标签。平台以数据库中的 current Binding 为唯一归属依据。完整后端键是
`(Source/provider, Host/node, guest type, VMID)`；cluster identity 只证明拓扑关系，不参与后端唯一键。
`ServerID` 是稳定业务身份，不随 node placement 改变；Binding generation 和 incarnation 只保存在平台数据库中。

- template 不创建 Server；
- 没有 current Binding 的 guest 进入 unclaimed；
- 数据库拒绝同一 node 上的同一后端键对应多个 current Binding；
- 外部删除进入 missing，不自动 destroy/tombstone；
- 外部删除后以相同类型和 VMID 重建的 guest 仍是同一 PVE 后端引用，平台通过配置和位置漂移提示管理员核对，不猜测它是否为新对象；
- 同一 cluster 内支持 PVE 原生任务迁移；外部跨 node 位置变化通过显式 rebind 接受。两者均保留 ServerID、guest type、VMID 和 IP，原子切换到目标 node 的 Binding、Network 与地址池。每张网卡须在目标 node 有唯一兼容的网络。当前原生迁移要求两端可访问同一共享存储。

平台新建的 PVE template 固定从 `100–999` 分配，普通 QEMU/LXC Server 固定从
`1000–999999` 分配；已有对象和显式 adopt 的对象保留原 VMID。用途由调用契约和 PVE
template flag 决定，不能从 VMID 反推对象类型。

VMID 自动分配在 durable cluster-scope allocator lock 内读取 cluster-wide guest inventory，选择用途
号段中的首个空闲值，再通过 PVE `/cluster/nextid?vmid=...` 断言该值仍为空闲，最后由平台
持久化预留。号段耗尽返回 terminal `capacity_exceeded`，不跨号段兜底。外部并发占用必须在
Provider 写入前重新核对；一旦写入结果不确定，不得换号创建第二个实例。

## 配置语义

PVE current config 是事实来源。配置 change plan 固定 PVE digest/pending、Binding generation 和 capability；dispatch 前变化返回 `config_changed`。Manager 不保存可覆盖 PVE 的完整 desired copy，也不在冲突时提供强制覆盖按钮。

PVE QEMU 与 LXC 使用不同 typed config；LXC hostname/CPU/memory/swap 不能套用 QEMU model，用户不能传 `netX`、raw config 或任意 storage string。

PVE QEMU 系统盘固定由 Profile 编译为 VirtIO SCSI。启用 IOThread 时使用
`scsihw=virtio-scsi-single` 和 `iothread=1`；这是 PVE 支持的逐盘 controller/IOThread ABI，不能伪装成
Native 的“每 VM 一个共享 controller”。系统盘 `system_disk_qos` 同时编译为 PVE 原生
`bps_rd/bps_wr/iops_rd/iops_wr`，清除模板遗留的 aggregate/burst throttle，写后接受 PVE 规范化的
`mbps_rd/mbps_wr` 并按精确值读回。RAID、ZFS mirror 或硬 RAID 是 Storage Pool 的后端事实，不改变
Guest 设备 ABI，也不替代逐 VM QoS；底层阵列过载应由容量规划和套餐 IOPS/BPS 上限处理，而不是关闭
IOThread。

## Task 与错误

PVE UPID 只是 Node Operation journal 与 Manager Operation 的 `provider_task_ref`。控制 lane 断开后先按 Operation ID/UPID 查询。只有 terminal PVE task、精确后端引用、位置和配置读回一致时，Manager 才写 terminal Operation。

Node 必须分别处理：UPID 查询暂不可用、task terminal 但 inventory 未收敛、task 丢失、late result、PVE lock 和 malformed JSON。无法证明结果时进入 `uncertain`，不能自动 replay。

## 流量计量

宿主机网络图将 RRD 的 bytes/s 换算为 bits/s。实例网络图使用 `/cluster/resources` 的累计字节差和实际采样间隔；首个样本及计数器回退后的样本用于建立基线。用量入账读取 Node Meter outbox。计量必须在每种受支持 PVE QEMU tap/LXC veth 组合上，用真实双向流量校准 Host RX/TX 到 Server ingress/egress 的映射。未校准的 bridge/veth/tap/offload 组合不能建立 MeterSource；Network 的 `counts_toward_allowance` 只决定流量是否消耗套餐额度。

PVE 的网卡 `rate` 按 MiB/s 生效。Node 将平台的整数 kbps 向下换算为最多六位小数的 MiB/s，读回时按最接近的整数 kbps 对照。已有网卡在下次由平台写回网卡配置时使用新换算。

迁移、interface 重建、Host reboot 和 guest lifecycle 删除计量点前必须写 boundary record；外部操作导致 source terminal counter 丢失时标记 incomplete，不用 RRD 或线性估算填账。

## PVE 9 验收

至少准备一个真实 PVE 9 cluster/standalone fixture，使用 Node 本地 root 权限，不创建 API token。按以下顺序验证：

1. Enrollment 与 cluster/topology/capability probe；
2. inventory、template、unclaimed、missing 和 placement/config drift；
3. QEMU/LXC create、start、shutdown、reboot、destroy；
4. config digest/pending 与冲突；
5. image/template、backup/restore、console；
6. node network typed read/write；
7. 同 cluster、跨 node Source migrate、稳定 ServerID 与 Binding generation；
8. UPID、gRPC/Daemon restart 和 uncertain recovery；
9. console number/string port 等已知标量差异；
10. QEMU 重装在 BIOS/UEFI 下先删除旧系统盘和启动状态再导入新系统盘，默认保留数据盘，显式格式化时重建数据盘；
11. QEMU/LXC Meter 双向校准与 migration boundary。

通过标准是 PVE 9 fixture 暴露的 capability 具有对应的平台语义；实际能力差异由 capability 显示。测试不得以版本判断、token client、raw CLI 或兼容 adapter 绕过 Node Driver。
