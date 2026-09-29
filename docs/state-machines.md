# 状态机

状态机只保存领域事实，不用 UI 文案或连接状态代替。任何自动转移都必须有可持久化证据；无法证明时停在非终态或 `uncertain`，不得猜测成功、失败或回滚。

## 通用 Operation

HTTP 未带 `Idempotency-Key` 的每次提交拥有独立身份；受理后以 OperationID 返回进度。同实例的未结束任务继续由资源锁互斥，任务结束释放占用。内置客户端不按内容缓存请求身份、不自动重试写请求。显式旧 key 仍可按调用者、方法、路径与输入重放；Panel 到 Node 的 OperationID、摘要与持久回执去重保持不变。

管理员批量 shutdown 的 `force_stop` 决定持久保存在 Operation 输入并纳入 Node 请求摘要：正常关闭等待 180 秒，超时强制停止。用户及普通单实例 shutdown 不设置该决定。失败任务的重新受理保留原决定并重新鉴权；请求体不能自行升级为管理策略。

Native shutdown 的后台 worker 由 Node runtime 管理；持久化 Provider 派发边界后才脱离 RPC 执行，整个执行期间持有原任务调用归属，重复提交及只读对账不得与其写入竞争。等待不占普通后台执行名额，短时 libvirt I/O 每 Host 限 32 个；每台的等待期限从关机请求下发完成后开始。Node 停止取消并回收 worker，重启只读核对已派发任务，不能重新下发或重新开始强停倒计时。
后台 worker 仍在执行时，对外进度为 running；磁盘 journal 保留保守的 uncertain 派发边界。进程退出后没有运行中 worker，不再投影 running，必须依据后端事实对账，不能把进程内的执行状态当作停机成功。

Native onboot 是 Node 本地、每次 kernel boot 的一次尝试队列，独立于 Panel Operation。
每项 `queued -> running -> succeeded|failed|uncertain`，显式操作抢先受理或迁移未授予启动资格时为 `cancelled`。
`running` 必须在 Provider 写入前持久化；Node 重启将它转为 `uncertain`，不自动重试。`queued` 可以续做；其他结果保留到下次 Host boot。
`on_boot_completed` 表示没有未处理项目，不代表全部启动成功；诊断使用逐项结果。迁移隔离、实例 marker 和最新已提交网络策略仍在每台启动前重新核对。
地址释放沿用原 NIC Operation：Host 撤权及读回成功后，同一完成事务释放 IPAM；失联、失败或 `uncertain` 不释放。未来分配不依赖旧释放任务的执行时序。

```text
queued -> running -> succeeded
                  -> failed
                  -> uncertain
        -> cancel_requested -> cancelled
                            -> running|failed|uncertain
queued -> cancelled
```

| 当前状态 | 允许转移 | 必需证据 |
| --- | --- | --- |
| queued | running | dispatcher 获得所有 durable lock，Node 接受相同 OperationID/input digest |
| queued | cancelled | 尚未 dispatch 的条件更新成功 |
| running | succeeded | Node/provider terminal success 且预期资源事实已确认 |
| running | failed | Provider terminal failure，且已知不会继续产生副作用 |
| running | cancel_requested | 用户/系统提交 cancel intent；不是终态 |
| running | uncertain | 无法确认是否执行、是否仍运行或部分成功 |
| cancel_requested | cancelled | Node/provider 确认未执行或安全停止 |
| cancel_requested | running | Provider 明确不可取消且仍在执行 |
| cancel_requested | failed | Provider 以失败终止且事实明确 |
| cancel_requested | uncertain | cancel/result 都无法确认 |

`succeeded/failed/cancelled` 是 terminal，late result 不能覆盖。`uncertain` 表示仍需查询执行或资源归属；不代表可以重发原请求。Retry 创建新 Operation，不让旧 Operation 回到 queued。

电源操作缺少 task ref 时，已达到启动/关机目标且没有活动执行器、PVE 配置锁或待执行重启，
可转为 `succeeded/target_state_observed`。重启结果不以运行状态推断；无活动执行器和配置锁时，
未达到目标或待应用配置仍存在的任务自动以 `failed/execution_stopped` 结束，保留 `execution_result_unknown`，不再次执行动作。
Panel 只有在同一事务提交新鲜实例观测后才释放此平台锁。
`server.unlock` 独立移除经管理员确认的 PVE 配置锁，不改变原 Operation 的锁或结果。

## Group、放置与用量就绪

Group lifecycle：

```text
active -> owner_unavailable -> active
active -> closing -> closed
```

最后可用 owner 的主动退出、降级和关闭账号在移交前被拒绝；安全 suspend 始终成功，并在同一事务把
Group 置为 `owner_unavailable`。该状态只冻结邀请、角色和委派的新增、修改与撤销，不改写历史
Membership/Delegation；每次访问仍按 current principal、Owner、generation 和 Server 状态判断。平台
administrator 任命一个 active current Membership 为 owner 后才恢复 `active`。关闭 Group 必须先完成
owner 移交并撤销 current 委派。

`UsageReadiness` 只有 `blocked/ready`。Server 在所有计入套餐额度 NIC 的 MeterSource 和 baseline
可验证后，才由显式激活事务进入 `ready` 并建立 Entitlement/Usage Cycle。已激活 Server 丢失计量点时
VM 继续运行，Usage 标记 incomplete、停止新的 quota 判定；已经生效的 Node 本地限制保持到
source stop 或 cycle end。不能补零，也不能把 Server lifecycle 改成 error。

## Server 状态维度

### Lifecycle

```text
provisioning -> active -> destroying -> deleted
      |           |          |
      +-> error <-+----------+
```

- `provisioning`：平台事实/reservation/Operation 已存在，后端可能尚不存在、部分存在或结果不明。
- `active`：存在唯一 current Binding；PVE 后端引用或 Native metadata 已验证。
- `destroying`：destroy intent 已持久化，Owner/Entitlement/Binding/IP/Volume 尚未释放。
- `error`：最近 lifecycle Operation 已明确失败；所有权和可恢复事实保留。
- `deleted`：已确认目标 backend incarnation 不存在，current Binding/IP/Volume 已按事务规则关闭/释放，tombstone 保留。

Create uncertain 时保持 `provisioning`；destroy uncertain 时保持 `destroying`。`error` 不表示资源不存在，也不能自动清空 Server。

BackupRestore 在原实例关机后覆盖当前磁盘，不创建替代 Server、Binding 或 Volume 集合。Node 完成写入、配置恢复及读回后保存完成回执。执行仍可能继续时保持 `uncertain`；已结束但完成不能确认时报告 `restore_incomplete` 并释放执行占用，磁盘可能已被部分覆盖，必须由新恢复操作明确重试，不能宣称旧数据未变。

### Administrative state

```text
enabled <-> held
```

- held：单个 Server 的 Panel 维护冻结，阻止新的普通业务自动任务和危险动作；不撤销已有 Operation 或 Node 本地执行授权，onboot 和救援到期收尾继续；
- held 不改 observed power，不重置 Usage Cycle，不转移 Owner。

`server.suspended` 是后端暂停策略的观测投影，与 observed power 分开。`suspend` 保存暂停策略并暂停 Guest，`unsuspend` 清除策略并恢复已暂停 Guest，已关机则保持关机。Native 在 ownership metadata 保存策略；PVE 在 Guest tags 中保存策略及原 onboot 值，暂停期间关闭自动开机，恢复时还原原值。执行失败后读回已经保存的策略和电源事实，再释放操作占用；失败不伪装成暂停/恢复成功。暂停期间只允许管理员恢复运行操作，held 仍可叠加冻结新入口。PVE LXC 不将实验性 checkpoint 冒充此暂停能力。

### Observed power

`running/stopped/paused/unknown` 只来自 Provider observation，并带 `observed_at/stale`。Host 不可达只令观测 stale/unknown，不改 lifecycle/administrative state。

## Binding 与 Inventory

Binding 状态只有 `current/ended`；generation 单调。`unclaimed/missing/conflict/drift` 是 reconciliation finding，不是偷偷改写 Binding 的别名。

| Finding | 含义 | 自动动作 |
| --- | --- | --- |
| unclaimed | backend object 无 current Binding | 只展示，可显式 adopt |
| missing | current Binding 的后端引用在 Provider 未找到 | 阻止危险写，保持 Owner/Usage，等待核对 |
| conflict | current Binding 唯一性冲突，或 Native metadata 与 Binding 不匹配 | 锁定相关 Server，不猜归属 |
| drift | backend config 或 Host placement 与 current Binding/revision 不同 | 更新 observed ；配置变化要求新 change plan，位置变化只能由显式 rebind 接受 |

PVE placement 变化时必须在同一 cluster identity 内按目标 Source/Host、guest type、VMID 和完整配置摘要
精确读回；Native
还必须匹配 metadata。验证通过后，在同一事务中结束该 Server 的旧 Binding、为目标 node 创建下一 generation，并切换资源位置；业务 ServerID 不变。

## Create / Provision

阶段：

1. `reserve`：事务写 Server、Owner/Plan interval、resource reservation、queued Operation。
2. `intent`：Node journal 写 OperationID/input digest/generation/intent。
3. `backend_create`：Provider 创建 backend incarnation。
4. `verify`：读取真实 backend ref、config 和 placement；Native 同时验证 metadata。
5. `bind`：事务建立 current Binding、allocation、Audit。
6. `activate`：Server active，Usage Cycle 从实际激活时刻开始。

| 故障点 | 唯一合法状态 | 恢复 |
| --- | --- | --- |
| reserve 前退出 | 无 Server/Operation | 客户端用同幂等键重试 |
| reserve 后、Node intent 前 | queued + reservation | dispatcher/reconciliation 继续 |
| intent 后、Provider 调用前 | running，Node journal 标记未调用 | 可安全继续同一 Operation |
| Provider 调用后无结果 | provisioning + Operation uncertain | 查 journal/task/backend readback；禁止用新 ID 再建 |
| backend 成功、bind 前退出 | provisioning + running/uncertain | verify 精确后端引用后 bind |
| verify 发现后端引用已被占用或 Native metadata 不符 | conflict | 人工 adopt/rebind/cleanup，不能夺取 |
| bind 后 activate 前退出 | current Binding 已存在 | 事务恢复/条件激活，不再创建 backend |

明确失败时只清理本 Operation 已持久化预留且后端引用仍精确匹配的资源；Native 还必须匹配
ownership metadata。无法确认归属时保留 error/uncertain。

## Reinstall

Reinstall 不创建新 ServerID、Owner、Plan 或 Usage anchor。阶段：

1. change plan/backup policy/revision 固定；
2. 可选 backup create + verify；
3. Meter terminal boundary；
4. 停止 guest；
5. 确认精确磁盘身份后删除旧系统盘和启动状态；选择格式化所有盘时同时删除数据盘；
6. 在原 PVE VMID 或 Native libvirt domain UUID 上复制新系统盘、重建启动状态并重新应用实例配置；
7. PVE QEMU 在同一任务内执行已授权的启动，并追踪 PVE 启动结果；
8. 核对 Provider 结果后提交 Volume 与 Binding 的下一 generation；
9. MeterSource 开新 epoch，Server 回 active。

| 部分成功 | 状态 | 规则 |
| --- | --- | --- |
| backup 失败 | Operation failed，原 Server 不变 | 不开始替换磁盘 |
| 停机结果不明 | running/uncertain，锁保持 | 读取 guest 状态；仍运行时只重试幂等停机，已停止则继续 |
| 旧系统盘已删除、新系统盘未完成 | running/uncertain，锁保持 | 不恢复旧盘；确认精确缺失或新盘身份后继续同一 Operation |
| PVE 磁盘导入结果不明 | Operation uncertain，锁保持 | 查 task 和精确磁盘 identity；禁止重放 import |
| PVE 启动失败或回执丢失 | 等待 PVE 启动任务结束或读回电源状态 | 保留已完成的换盘结果，避免重发启动；已确认开机则完成任务，否则提交新 Binding 并记录启动错误 |
| Native domain 已取消定义、重建未完成 | running/uncertain，锁保持 | 按已记录的 domain UUID、系统盘和启动状态 identity 继续同一 Operation |
| Provider 已完成、generation 未提交 | running/uncertain | verify 精确 backend object 后原子切 generation |
| Binding 已切、UI 未更新 | 后端事实已完成 | reconciliation 收敛，不回滚 Binding |

## Destroy

阶段：

1. 验证 API token 或浏览器近期认证、policy、current generation 和无冲突；
2. Server 进入 destroying，锁定 Owner/Entitlement/Binding/IP/Volume；
3. Meter terminal boundary；
4. Provider 删除精确 incarnation；
5. verify incarnation 不存在；
6. 事务结束 Binding/assignment/entitlement/cycle，释放受控资源，写 tombstone。

Native Node 明确报告 `destroy_not_started` 时，Panel 在同一事务中将任务标记为失败、恢复实例为 `active` 并释放任务锁。进入关机、移除虚拟机定义或清理卷的步骤后，执行结果不明时保留 `destroying` 和任务锁，等待核对。

网络/进程故障只影响 Operation 状态，不允许在 verify 前进入 deleted。backend 已消失但终值/备份/Volume 清理不完整时保持 destroying 或 error，由人工 resolve 逐项确认；不能级联删除历史。

## Migrate

PVE 同集群跨 node 迁移支持已关机 QEMU/LXC 的 `offline`、运行中 QEMU 的 `online` 和运行中 LXC 的
`restart`。受理时冻结目标 Host 的网卡落点，并在其地址池预留现有 IP。完成时在同一事务中切换
Binding、NIC Network 和地址池，保留 ServerID、IP、Owner、套餐和用量周期。确认拒绝后释放目标预留，
结果不明时保留预留直至核实。外部迁移的显式 rebind 使用同样的切换。

### Native 冷迁移

`reserved -> source_stopped -> destination_staged -> destination_ready -> binding_switched -> source_retained`

源与目标 Host 各自持有自己的 UUID 分配。换址时在传输前预留地址，目标端校验复制结果后更新 NoCloud 网络配置。
Binding 切换时提交目标地址，保留源端的处置会释放目标预留。目标只自动启动一次，失败后保持 stopped 并开放普通启动操作。父 Operation 在 `source_retained` 成功结束，
但 Server 独立保持迁移中。源 Domain 保持 stopped、关闭 autostart，并脱离 current Binding；源文件只有人工
确认“结束迁移”后才删除。当前保留事实只在 `retained` 与 `cleaning` 间转换：失败回到
`retained`，成功后删除该事实，历史由迁移 Operation 和 Audit 保留。

若 Binding 切换前任一端状态不明，Operation 进入 uncertain。人工 resolve 必须同时检查两端
domain UUID/incarnation、磁盘 digest、Meter boundary 和 network ownership，选择 current endpoint；
选择 destination 时仍进入 `source_retained`，不立即删除 source。

### PVE QEMU ↔ Native QEMU 跨 Provider 冷迁移

`reserved -> source_preparing -> source_stopped -> destination_preparing -> destination_staged -> transferring -> destination_ready -> binding_switched -> meter_starting -> source_retained`

只允许同架构、已停止、使用 portable ABI 与 generalized Linux 镜像的实例。默认按网卡已有的地址族预留目标地址。IPv4 须满足原分配方式和数量，普通 IPv6 无同长度前缀的可用地址时留空。显式 `preserve_ip=true` 要求保留全部原地址。目标只自动启动一次；Binding、地址租约和 MeterSource 切换后保留 source，直到人工结束迁移。任一端事实或配置摘要无法证明时进入 `uncertain`。

### Native hybrid migration

`planned -> endpoints_prepared -> migrating -> destination_ready -> binding_switched -> destination_resuming -> source_retained`

该流程使用独立 `LiveMigrationSession`，不创建可断点 `DataTransfer`。所有可写盘都复制到独立目标存储；
迁移前固定 machine ABI、CPU baseline、disk coherency、network/filter、Meter boundary 和两端限时身份。
UEFI NVRAM 与 swtpm state 跟随 libvirt/QEMU migration stream。目标 resume 只调用一次，然后按实际
running/paused/stopped 结果进入 `source_retained`。连接中断时只观察两端事实，不重放 Provider 操作。
同一阶段正在执行时，重复投递返回可重试的 `operation_conflict`，不改写阶段状态；已完成的
重复投递返回持久化结果。派发只允许一次 `intent -> running`，Node 重启后遗留的 running
阶段仍按 uncertain 处理，不重新执行。
在线迁移要求两端共享原有地址池。PVE 与 Native 之间只支持冷迁移。

## Backup / Restore

Backup：

```text
reserved -> reading -> object_staged -> verified -> available
      |          |             |          |
      +----------+-------------+--------> failed|uncertain
```

`available` 必须有 repository object ID、size、digest、Server/generation/Volume set 和 consistency level。上传成功但 manifest/verify 未提交时为 staged/uncertain，不进入 retention 基线。

请求的一致性来自固定的 PlanRevision：`consistency_failure=fail` 时 Guest Agent 缺失、freeze 失败或无法
证明 guest-frozen 都使备份失败；只有 `allow_crash_consistent` 才能明确产出 crash-consistent 结果。
Provider/Node 必须回报实际一致性，Manager 不做静默降级。任何路径都要在 attempt 终态前确认 thaw；
thaw 失败即使对象可用也产生解冻恢复事件，备份任务保留真实结果。

Restore：

```text
planned -> source_verified + target_stopped -> current_disks_overwritten
        -> current_configuration_preserved -> completion_receipt
        -> optional_start -> inventory_recorded -> completed
```

恢复保留 ServerID、Binding generation、Native domain UUID 或 PVE VMID。Native 保留当前 XML、网络和初始化盘；PVE 在原 VMID 执行 archive restore，再恢复当前资源、网络、防火墙和初始化盘内容，随后按请求启动。备份不覆盖当前 IP/密码初始化意图。校验源失败且尚未开始写盘时旧磁盘不变；写盘后失败不能保证旧内容。retention 不删除正在 restore、被 refcount 引用或作为增量基线的对象。

备份校验只有 `healthy` 结果才将 Task 标为成功；`corrupt`、`missing` 将 Task 标为失败并进入“待处理”，同时保存对应备份健康状态。健康恢复不发送“备份状态异常”通知，原失败 Task 的处理记录独立保留。定期校验由备份调度器再次创建任务，不提供通用 Server 操作重试入口。

## Host Enrollment

```text
默认 SSH：
host_key_probed -> host_key_confirmed -> bootstrapping
-> dedicated_key_installed -> hello_verified -> enrolled
```

任一步可进入 `failed`，但 bootstrap credential 不持久化。Manager 退出前未到 `hello_verified` 时，流程不能自动恢复；重新开始必须再次输入 credential。host key 变化进入独立 `host_key_change_pending`，不能从连接错误自动转回 confirmed。

手动备用路径不增加 Host lifecycle 或持久配对状态。Host 在 package 校验、CSR 签发和主动回连期间始终是
`pending`；只有同一 release/installation/identity 的 hello、Provider probe 和 health 全部通过后直接转为
`enrolled`。5 分钟窗口只存在于 active Panel 进程，退出、取消或超时后重新开启。

Host lifecycle：`pending -> enrolled -> removed`，待接入 Host 也可直接 `pending -> removed`。
`maintenance` 是已接入 Host 上独立、可逆的布尔开关，不是 lifecycle。开启后停止新 placement
和业务写入，但保留控制通道、监控、计量与版本维护；已接入 Host 仅在维护模式且不存在
Blocking resource 时才能转为 `removed`。

`enabled` 同样不是 lifecycle。`false` 只把 Host 排除出新建 Server 和迁移目标选择；当前 Server
仍可启动、关机、重启、重装和迁出。它不替代维护模式，也不增加 draining 状态。

控制身份 repair 不改变 Host lifecycle：`active -> active + pending -> new active`。SSH repair 或出站配对失败、Panel 退出或新指纹未回连时旧 active 记录不切换；重试撤销不可用 pending 并建立新的唯一 pending。只有相同 installation ID 使用 exact pending fingerprint 完成 hello 后才能事务提交；Provider 不可达不阻止身份修复。

## Release Update

root-owned journal 状态：

```text
queued
-> resolving
-> downloading
-> verifying
-> platform_preparing
-> panel_preparing
-> panel_switching
-> schema_migrating
-> panel_starting
-> committing
-> cleaning
-> done
```

Panel 事务持久化后失败可进入 `update_incomplete`，恢复操作只能继续同一签名包。数据库迁移开始后只允许
幂等重试并向前完成；不能启动不支持新 schema 的旧 Panel。

Panel 到达 `done` 后才启动独立的 Node 更新队列。每个 Node 的状态为
`queued -> running -> succeeded|failed|skipped`；失败任务最多执行三次，第三次失败保留在 Node 更新记录。Node 队列不改变
Panel 事务结果，也不把平台重新置为维护模式。

## Meter SQLite Outbox 与 Usage Ingest

Node 在一个本地 SQLite transaction 中批量提交到期 record 与 source checkpoint。record
提交后不可修改，checkpoint 是每 source 的可覆盖最新状态；未提交事务在断电后整体回滚，不存在
“修复半条记录”或跳过 sequence 的路径。

source 持久状态只有 `active -> ended`。`source_start` 基线 record 与 active checkpoint、terminal boundary record 与 ended checkpoint 分别在同一 transaction 提交。单一 source 无法取得 terminal counter 时不伪造 record，而是持久化带原因的 incomplete ended checkpoint；只有 outbox 容量耗尽等整个 stream 的损失才写 sticky integrity evidence。

- Manager 以 `(HostID, installationID, sequence)` 幂等插入；
- Manager 在同一事务推进 `UsageCycle/MeterSource` 累计 cursor，读取当前额度不扫描 raw ledger；
- Manager 的 Usage Ledger transaction 成功后才 ACK 连续 sequence 前缀；
- Node 在同一事务推进 ACK 水位和积压计数。完整确认的前缀块按保留期限和容量回收；
- 终态 MeterSource 只有在中央已记录 complete/incomplete closure 后才确认并回收 Node checkpoint；该确认与 record ACK 独立；
- ACK 丢失会重复传输，但中央唯一约束保证不重复统计；
- Panel 或控制网络不可达只增加 outbox backlog，不改变计量完整性；
- SQLite 损坏、sequence 不连续或硬上限耗尽才标记 usage incomplete；
- sticky stream loss 只在完整 ACK 前缀排空、活动 source 全部关闭并轮换 epoch 后封口；
- 已封口损失保留起止时间，供 Host 计量诊断；
- 硬上限不能覆盖最旧未 ACK record，也不能跳过新 sequence 伪装正常。

Meter interval：`open -> complete|incomplete`。接口重建、Host 重启或迁移会结束 epoch。周期边界沿用当前 epoch；缺 terminal counter、clock skew 或 sequence gap 只能进入 incomplete。

## Usage Cycle

```text
open -> closing -> ready -> finalized
```

- `open`：接收周期内的计量记录。
- `closing`：等待可回放的计量记录，汇总有可用累计读数的区间。
- `ready`：已汇总，待后台完成结算。新发现的来源损失可将周期退回 `closing` 重新汇总。
- `finalized`：周期汇总和用量明细固定。

升级时，旧的待复核和已汇总周期根据是否到期恢复为 `open` 或进入 `closing`。历史调整仍随周期详情和汇总导出提供。
Owner 在 VM 无未完成操作时立即转移，当前周期用量和额度整体随 Owner 转移。Plan 变更立即创建新的生效区间，当前周期同时采用新额度并保留已用流量。Node 收到新额度后根据可信累计值重新判断是否需要限速或断网。计量证据失效时保留已施加或待确认的限制。重装、后端重建、迁移、hold 和 suspend 沿用 `ServerID` 的当前周期。

## Task 待处理

失败且尚未记录 `reviewed_at`、执行结果 uncertain，或迁移清理失败未完成时显示“待处理”。标记已处理只适用于明确失败；uncertain 通过恢复流程结束，清理问题在实际清理成功后消失。处理时间不改写任务执行结果。

## 人工 Resolve 契约

人工入口只针对 documented uncertain/review state，必须提交：

- actor 与 API token/浏览器近期认证；
- 当前 Provider/Node/Meter SQLite evidence；
- 选择的真实终态；
- cleanup/Binding/Usage 影响预览；
- reason。

Resolve 使用条件更新，evidence 获取后任何 generation/revision/task ref 变化都返回 conflict。系统不得提供“强制成功”“清空锁”这类跳过领域事实的通用按钮。

## 计划维护

`draft → published → in_progress → completed`，前三个状态均可转为 `cancelled`；终态不可修改。预计时间不触发状态变化，实际完成必须由管理操作确认。每次修改条件匹配 revision，并原子保存历史、当前影响关系与通知。Host maintenance、电源及 Operation 状态均独立，详见 [计划维护](maintenance.md)。
