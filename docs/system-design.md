# 系统设计

## 设计不变量

1. `ServerID` 是不可复用的平台身份；ServerID 独立于后端位置，跨 node 保留业务身份，只切换 Binding。
2. 一个 Server 至多一个 current Binding；一个 backend incarnation 至多属于一个 current Server。
3. lifecycle、administrative state 和 observed power 分列保存。
4. Owner、Plan 与 Binding 使用生效区间，历史不可覆盖。
5. 发布后的 Plan/Profile revision 不可修改。
6. 所有副作用由 durable Operation 驱动；危险结果不明时不自动重试。
7. 图表指标不能进入用量账本；套餐额度只使用累计整数 bytes。
8. secret 只存在于专用生命周期对象，普通 payload、Audit 和日志不含明文。
9. PVE 配置以 PVE 为事实来源；Native 配置以不可变 `NativeConfigRevision` 为期望状态。
10. 数据库 schema migration 只允许单向前进。
11. Group 只委派 action，不成为 Owner 或用量归属主体；安全 suspend 不能被“最后 owner”阻塞。
12. Host 能力和 Native 配置兼容性来自具体观测；`UsageReadiness` 不复制 Server lifecycle。
13. Host 是产品中的一级计算资源；每台 Host 恰有一个内部 Source，PVE cluster 不形成产品资源。

## 标识与引用

- ServerID、OperationID、UserID、PlanID 等使用不可复用的 opaque platform ID；内部 Source ID 不进入产品路由。
- HostID 是平台分配的自增整数，只表示平台 Host，不等于 PVE node ID。
- backend ref 是 Binding 的 typed value：PVE 完整键为 provider + host + guest type + VMID，Native 为 provider + domain UUID。
- Binding `generation` 从 1 开始单调递增；历史行不可改写为 current。
- incarnation ID 是每次后端对象创建时的随机值，用于区分 VMID/domain 的复用。

## 核心存储模型

以下是领域存储模型。

### 内部 Source（物理表 `providers`）

保存 SourceID、kind、profile、lifecycle、enabled、capabilities、created_at 和 last_synced_at。kind 只接受
`pve`、`native_qemu`；profile 接受 `pve`、`native_qemu`、`virtfusion`，并固定配置权威。`native_qemu`
与 `virtfusion` 共用 Native Node Driver，前者由 Panel 直接管理配置，后者允许兼容模式接管实例、显式接管配置权和恢复
VF 配置。Source 在 `POST /hosts` 的同一事务自动创建，与 Host 一对一；没有独立的公开 CRUD、显示名称
或产品生命周期。

Host 开启维护模式并通过移除检查后同步 tombstone Source。存在 current Binding、reservation 或 Operation 时不能移除。

### hosts、host_identities 与 host_control_identities

`availability_zones` 是扁平的计算、实例和 IP 组归属边界，初始化时写入唯一默认可用区。`hosts` 保存 HostID、AvailabilityZoneID、
内部 SourceID、display name、可选 SSH address/port、可选 data-plane address、固定 host key、
installation ID、profile、lifecycle、enabled、maintenance、Node version、capabilities、
clock/Daemon/Meter health 和 last_seen_at。`servers.availability_zone_id` 始终跟随当前 Host Binding；创建前用它
限制候选 Host，Binding 切换时同步更新。

`host_identities` 为通过 SSH 接入的 Host 保存独立 SSH maintenance Ed25519 public key 与加密私钥、key version、状态和轮换时间。私钥使用 credential keyring 加密；数据库与日志永远不保存明文。手动出站接入的 Host 不创建该身份。

`host_control_identities` 保存由 Panel 私有 CA 签发的每 Host mTLS 客户端公开证书、certificate/key fingerprint、serial、有效期和 pending/active/revoked 状态。SSH 首次安装由 pinned bootstrap 通道交付 identity；手动接入、续期和出站修复的私钥由 Node 本地生成并只以 CSR 暴露公钥。显式 SSH 或出站 repair 可撤销不可达的 pending、保留唯一 active 并建立新的 pending；只有 exact pending fingerprint 回连后才在同一事务切换。运行时必须同时匹配 HostID、installation ID、lifecycle，以及 active 指纹或轮换/repair 中的唯一 pending 指纹。

唯一约束至少覆盖：

- active Host display name 全局唯一；
- `(source_id, installation_id)`；
- current active identity per Host；
- current active/pending control certificate per Host；
- 每个内部 Source 至多一个未移除 Host。

PVE 观测可保存本机发现的 cluster node 名称和在线状态，用于批量生成待接入 Host。cluster identity
取 PVE root CA 证书 DER 的 SHA-256 指纹，是内部拓扑与协调事实：用于阻止同一物理 node 重复接入，并为
VMID 分配和节点间迁移提供 cluster scope；它不参与 PVE 后端唯一键，也不产生 cluster API 或产品层级。

### servers

`servers` 保存 ServerID、kind、lifecycle、administrative_state、suspended、destructive_lock、创建/删除时间和 tombstone reason。它不保存可被覆盖的 current Owner/Plan，也不保存后端完整配置副本。PVE 原生迁移和显式 rebind 在同一事务中关闭旧 Binding、建立下一代 Binding，并切换资源位置；Server 与业务归属保持不变。

删除后保留 tombstone，ServerID 永不重新分配。

### groups、access 与 usage readiness

Group、Membership、Invitation 与 ServerDelegation 都保存 current generation 和不可覆盖历史。Group role
只管理成员关系，ServerDelegation 的 action set 仍受 current principal、Owner、Plan policy、Server state
与 Host capability 收窄。最后可用 owner 被 suspend 的同一事务撤销其 session/token并把 Group 置为
`owner_unavailable`；历史委派不批量重写。

Host 保存 probe 得到的具体能力，放置按套餐资源、架构、Provider、网络、存储、镜像、容量和能力逐项
匹配。Host 的容量策略只保存总 vCPU、总内存和总存储三项绝对预留上限，零值表示不设置该项调度
上限；PVE 存储物理值来自当前可承载虚拟机磁盘的 inventory，Native 来自管理员允许的
StorageLocation，各目标容量和余量独立检查。Server 的 `UsageReadiness` 只保存 `ready/blocked`、稳定 reason、evaluation generation 和各计入
套餐额度 NIC 的 MeterSource 映射；它只 gate Entitlement/Usage Cycle，不作为第二套 lifecycle。

### server_assignments 与 server_entitlements

`server_assignments` 绑定 Server、User 和 `[effective_from, effective_until)`；`server_entitlements` 绑定 Server、PlanRevision、UTC cycle anchor 和同样的生效区间。

数据库保证每个 Server 在任一时间点至多一个 Owner 和一个 Plan。普通变更从下一 Usage Cycle 边界生效；立即转移必须先显式关闭当前 cycle。

### plans、plan_revisions、provisioning_profiles

Plan/Profile 的 draft 可编辑。publish 创建不可变 revision；已被引用的 revision 只能 retire，不能 update/delete。

`PlanRevision` 保存资源额度、与 `resources.nics` 一一对应的网卡 IP 权益、SelfServicePolicy 与 CD/DVD 许可。`ProvisioningProfileRevision` 为每张网卡指定业务网络，IPv4 和 IPv6 地址池均可省略。选中地址池时校验套餐规定的分配方式、数量或前缀长度。允许 IPv6 资源不足时跳过分配的套餐，在同一保存点内分配中转地址和委派子网，容量不足时两者一起回滚。Host 保存本地流量策略及不可变修订历史，Usage Cycle 在边界固化实际宿主机策略。create/reinstall Operation 固定实际 revision ID。

### server_bindings

字段包含 ServerID、内部 SourceID、HostID、typed backend kind/ref、generation、incarnation ID、bound_at、unbound_at 和 current 标志。

必要约束：

- 一个 Server 至多一个 current row；
- PVE current backend ref `(provider_id, host_id, guest_type, vmid)` 唯一；
- Native current backend ref `(provider_id, domain_uuid)` 唯一；
- `(server_id, generation)` 唯一且 generation 不可倒退；
- unbound history 不得重新标记为 current。

PVE 归属只由 current Binding 决定，不向 guest 写所有权标签；未绑定的后端对象进入 unclaimed。
Native 还必须让 libvirt XML metadata 与 Binding 的 ServerID、generation 和 incarnation 一致。

### native_config_revisions 与 observed_servers

`native_config_revisions` 只保存 Native 完整 desired revision；PVE 不写入该表。每个设备/策略记录 typed effective value、来源和 `canonical/compatible/preserved_only` 管理级别。公共 change-plan/profile envelope 与 PVE QEMU、PVE LXC、Native QEMU typed body 分离。`observed_servers` 是带 persistent/live Provider revision/digest、Host placement、power 和 observed_at 的投影。

PVE 不持久化可与 PVE 竞争的完整 desired config，只保存用于 change plan 冲突检测的 digest/revision 和 inventory 投影。

### operations、operation_locks 与 idempotency_keys

Operation 保存 type、principal、resource refs、normalized input digest、state、phase、dispatch count、provider task ref、retry_of、cancel capability、created/started/finished 时间和脱敏错误。

状态固定为 `queued/running/cancel_requested/succeeded/failed/cancelled/uncertain`。terminal row 不允许被晚到结果覆盖。

任务历史到期时，同一事务标记历史过期并删除该任务的步骤。后续清理重试仍可更新清理状态并发送通知，不再追加已过期的步骤。

Node 已确认成功并持久化到 dispatch 后，`uncertain` 可转回 `running`，继续完成 Panel 的库存和资源提交；期间保留原 Operation 锁，不重新执行 Provider 写入。没有该成功事实时，数据库拒绝这条转换。

锁以 typed `(resource_kind, resource_id)` 表示，跨资源按固定全序获取。Server 写操作必须持有 ServerID 与 current Binding generation 对应的 durable lock。只有 terminal 事实或经审计的 resolve 才释放，不能用 TTL 猜测结束。

幂等键以 `(principal, method, normalized_scope, key)` 唯一，并保存 input digest 与 OperationID。相同键不同 digest 返回 conflict。

### operation_secrets

保存 OperationID、direction、purpose、retention、cipher/key version、expires_at、state 和 ciphertext。不可变字段作为 AEAD associated data。

输入 secret 的状态为 `created -> delivered -> applied`，结果不明时保留密文但禁止自动重投。普通输出
secret 为 `created -> claimed|expired`，只显示一次；平台生成的初始/重置密码使用 `until_replaced`，保持
`created` 并由 `guest_credentials` 绑定当前 Owner、Server 和 Binding generation。凭据被替代、重装、
转移或销毁时转为 expired 并擦除密文，只保留不含值的审计事实。

### object_endpoint_revisions、backup_repository_revisions、data_transfers 与 live_migration_sessions

`ObjectEndpointRevision` 是管理员发布的 typed 对象端点，只允许 local mount、HTTPS WebDAV、SFTP、FTPS、S3-compatible 与受限 rsync-over-SSH；PBS 使用独立 `BackupRepositoryRevision`，不伪装成 byte endpoint。`DataTransfer` 保存明确 purpose、OperationID、endpoint revision/Host、object manifest、size limit、digest、chunk/offset、expires 和 state，不存用户 path、任意 URL、remote syntax 或通用 argv。`LiveMigrationSession` 只承载同 Provider Native hybrid migration 的限时互认证、阶段和实际 libvirt 结果，不复用 DataTransfer offset 状态机。

### networks、addresses、nics、reverse_dns_requests、reverse_dns_revocations、storage_pools、storage_locations 与 volumes

PVE 的 Network 和网桥映射按节点管理。同一可用区内，后端类型相同的兼容 Network 可绑定同一个 IP 组，分配和回收以组为单位。
同集群迁移沿用目标网络已经绑定的地址池租约。目标缺少共享池时，经用户确认才随机预留替换地址，且仅支持停机迁移。

Network 保存 Provider 范围的逻辑网卡语义、topology/capability、DNS、VLAN 与 `counts_toward_allowance`，只能映射到所属 Provider 的 Host。NIC placement 固定每一代绑定的 Network 和网桥。IP 组由同一张 `network_prefixes` 表保存，使用显式 `family=4|6` 区分 IPv4/IPv6，归属一个 AvailabilityZone。IPv4 和 IPv6 普通地址池保存 CIDR、gateway、已导入地址范围和管理 reservation，可导入单个地址、连续范围或整个 CIDR。IPv6 委派池只保存父级 CIDR 与分配前缀长度，总量和余量实时计算，实际预留时才把选中的子网写入 `prefix_delegations`，不预展开子网或 IPv6 地址。管理页面按地址族分 Tab，但使用统一 API 和 ID 空间。同一 NIC 可从一个 Network 获得双栈资源；新分配必须使用当前 Host 可用区内的 IP 组。迁移 IP 组只改变未来归属，已分配地址和子网保持绑定；写入使用当前非空闲数量做 compare-and-swap。数据库保证同 Network 地址和 MAC 唯一。地址 reservation、IPv6 子网 allocation 与普通地址 assignment 使用独立表和分配器；当前 IPv6 子网只经 Native routed binding 路由到同 NIC 的 IPv6 next-hop。

ReverseDNSProvider 保存 RFC 2136 TCP endpoint、zone、TSIG metadata、审批策略和加密 credential；Network 只保存 Provider ID。ReverseDNSRequest 按 assignment 保存不可覆盖的 generation 和 `pending -> applying -> applied|failed`、`pending -> rejected`、terminal `-> superseded` 状态。外部 DNS 是独立故障域；设置失败只记录请求失败，不回滚或破坏当前 IP assignment。任何已经尝试过 PTR 写入的 assignment 在释放时由数据库边界自动生成 ReverseDNSRevocation；后台使用幂等 RFC 2136 RRset delete 重试，成功前分配器继续隔离该地址。委派池按子网隔离，自动分配、VF 原址导入和余量统计共用同一规则。

PVE Volume 只能属于 inventory 自动维护的 StoragePool，并记录 PVE 返回的 backend object；Native Volume 只能属于管理员确认且由 Node 固定 mount identity 的 StorageLocation，并使用带 ownership token 的 object path。两者均绑定 Server generation。reservation 在 Operation 同一事务建立，只有确认后端资源不存在时释放。

### meter_sources、usage_records 与 usage_cycles

MeterSource 的身份包含 ServerID、NIC ID、ProviderID、HostID、Binding generation、installation ID、boot ID、namespace/ifindex、MAC、counter epoch 和 `counts_toward_allowance` 快照。Node 只在中央已持久化终态后回收对应 checkpoint；Usage record 仍由独立的全局 sequence ACK 保护。

原始 Usage record 按 `(host_id, installation_id, sequence)` 的连续 ACK 契约幂等摄取，分别保存累计 ingress/egress、UTC、monotonic elapsed、epoch、boundary 和 completeness。TimescaleDB 要求 hypertable 的唯一索引包含时间分区列，因此同一 PostgreSQL 事务用 ACK watermark 和顺序校验保证全局 sequence 去重。counter 与 cycle byte quantity 使用带非负约束的 `BIGINT`，应用边界拒绝超过 `int64` 正数范围的值；HTTP 使用十进制 string，避免浮点转换。

Usage Cycle 保存 Server、Owner interval、PlanRevision、Host 流量策略修订、UTC anchor、cycle months、ingress/egress、`ingress|egress|both` 计入方向、counted/included/overage bytes、预警阈值、超额动作和结算状态。服务更换 Binding 时，周期继续累加各代计量源的用量。周期结算后汇总固定，历史调整继续读取和导出。

正常摄取从 `usage_counter_heads` 读取每个来源的最后一条有效记录。批内按序号校验，拒绝的记录不推进来源计数，来源尚未注册时停止推进 Host 的 ACK。补写历史记录时，从早于该序号的原始记录和保留锚点中取最近计数，已推进的来源和账期游标不会回退。

`usage_rollups` 保存原始记录归档后的用量增量、sequence 范围和 SHA-256。小时汇总保留 90 天，日汇总保留七年。
日汇总还用于标记已归档的来源日，清理时须保留原始记录和账期区间仍依赖的日汇总。
`usage_counter_anchors` 保存下一压缩日所需的最后绝对 counter。未确认周期保留精确边界记录，避免 1–12 月周期依赖完整 raw
明细。Hybrid 迁移只在当前 Usage Cycle 保存目标 Binding generation 对应的 quota carry，不改写中央累计量。

MetricSample 与 Usage record 使用不同表和 retention。Mbps 由相邻有效 counter 派生，不能反算套餐用量。

### audit_events 与 outbox

Audit append-only 保存 actor、role、typed action/resource、当时 Binding、Operation、脱敏 before/after、结果和 request ID。

业务事实与 outbox event 在同一事务写入。delivery 至少一次并复用 event ID；Task 标记已处理不修改执行结果或 Usage 事实。

## 事务边界

以下事实必须在单个 PostgreSQL transaction 中完成后才能对外确认：

- Server + assignment + entitlement + reservation + create Operation；
- Operation state transition + lock change + Audit + outbox；
- Usage record insert + contiguous ACK watermark；
- cycle finalize + line items + Audit；
- current Binding close + next generation Binding open；
- Provider/Host lifecycle transition + blocking-resource verification。

外部 Provider 调用不能包在数据库事务里。使用“先写 intent，再调用，再条件更新”的状态机，不用长事务假装分布式原子性。

## 一致性语义

### PVE

inventory 读取 PVE 当前状态并按 provider、host、guest type、VMID 与 current Binding 对账。外部删除、
manual clone、placement 变化和配置漂移产生 `missing/unclaimed/drift` finding。PVE 删除后
复用相同 guest type 与 VMID 时，后端无法提供稳定的新身份；平台保留原 Binding，并把配置或位置
差异作为 drift 交给管理员核对。普通同步不能自动转移 Owner、结束用量周期、释放资源或改变
Binding。`adopt` 只认领未绑定后端；`rebind` 只接受同一 PVE cluster 内、后端引用和完整 digest
均可读回的外部位置变化，并保持同一 Server 完成位置切换；`retire` 只在显式确认后端已不存在后走 Server destroy/tombstone 状态机。
三者都是 durable Operation。

平台创建的 template 使用 VMID `100–999`，平台创建的 QEMU/LXC Server 使用
`1000–999999`。这是分配策略，不是对象分类规则；既有或 adopt 的对象不迁移 VMID。Manager
以 cluster-scope durable allocator lock 串行化“选择、预留、Provider 接受”区间，号段耗尽直接
终止 Operation 并释放其预留资源，不切换到另一用途号段。

### Native

Manager 写入 immutable `NativeConfigRevision`，Node 根据 revision 生成 libvirt 配置并分别上报 persistent/live observed state。配置变更先生成 change plan，确认 digest 和 current revision 后才创建 Operation。纯 Native 接管只转换为 Panel 配置权威；VirtFusion 接管前额外保存完整加密恢复包。接管后无法将配置权交回 Provider。

### Operation

Manager 到 Node 是至少一次投递，Node 对 Operation ID + input digest 做幂等。gRPC control lane 断线后查询，不自动重发危险动作。人工 resolve 必须记录依据、actor 和选择的真实终态。

## PostgreSQL 与 TimescaleDB 基线

- Panel 只支持 PostgreSQL，并强制启用 TimescaleDB；Node Meter SQLite 是独立的宿主机本地存储，不是 Panel 数据库兼容路径；
- 新安装采用 PostgreSQL 18 和 TimescaleDB。签名 release 的 `database_runtime` 固定两个上游版本和仓库签名密钥指纹。安装器核对已有集群的主版本，Panel 升级不迁移数据库集群。
- database-owner credential 只由 root 停服迁移与恢复使用；Panel service 的 runtime role 不拥有数据库、schema、表或通用 TimescaleDB 管理权限，只保留业务 DML、序列、只读投影和固定 Usage 安全水位函数；
- schema version 由 EiluneKit/Goose 管理且严格递增，普通启动只校验当前版本，不隐式执行 migration；
- migration 只允许向上执行；管理员在升级前维护与 release、schema、keyring 匹配的 `pg_dump -Fc` 备份。schema migration 开始后，更新失败保留候选包和持久化事务，只允许幂等重试并向前完成，不自动启动旧 release；
- `metric_samples` 与 `usage_records` 是 hypertable，指标聚合由 continuous aggregate 拥有；Usage 日汇总、checksum、完整性和安全删除水位仍由应用拥有；
- 服务用户持有的 `/var/lib/virtoka/panel.lock` 防止同一安装并发启动 Panel 或维护命令；root 维护命令创建锁时继承状态目录 owner。不支持多个 Panel 共享写入。

## 错误契约

稳定领域错误为：

`not_found`、`forbidden`、`validation_failed`、`capability_missing`、`config_changed`、`conflict`、`host_unreachable`、`provider_unavailable`、`operation_uncertain`、`secret_expired`、`maintenance_mode`。

错误包含 request ID 和有界结构化 details。PVE HTML/stderr、libvirt XML、QMP payload、路径、命令和 secret 不直接返回客户端。

## 计划维护公告

维护公告、不可变版本、当前影响投影和历史受众分表保存。管理命令通过现有幂等事务提交，并在同一事务写入 outbox；通知 worker 按稳定 ServerID、当前 placement 和 Owner 核对范围，投递前再次验证受众。VM 通知读取执行资源授权并裁剪管理范围。详情见 [计划维护](maintenance.md)。
