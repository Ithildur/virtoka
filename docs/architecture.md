# 架构

## 运行形态

系统由一个 active Panel 和每台 Host 上的一套 Node 组成。

```text
Browser / Public API
        |
        v
Manager (HTTP, Auth/RBAC, Domain Services, Scheduler)
        |
        +-- PostgreSQL + TimescaleDB: platform facts, Operation, Audit, Usage Ledger
        |
        +-- mTLS gRPC control registry <===== outbound TCP/HTTP/2 ===== Node Daemon
                                                                    |-- PVE Driver -> local pvesh
                                                                    |-- Native Driver -> local libvirt/QMP
                                                                    |-- Operation journal
                                                                    `-- Meter -> local SQLite outbox

SSH (pinned host key): primary bootstrap + fixed restart/repair
Manual package + short pairing: outbound-only fallback
```

Panel 负责决策、授权和持久化平台事实；Node 负责宿主机上的特权执行、长任务接管和计量。Node 主动建立长期 mTLS gRPC 控制连接；SSH 是带固定 host key 的默认安装和固定重启/修复入口，不承载业务 RPC。没有入站 SSH 的 Host 可由管理员传入签名手动包，并通过短时 HTTPS 配对取得 Node 本地 key 对应的控制证书。

Host 是公开产品边界。每台 Host 在创建事务中获得一个一对一的内部 Source，用于隔离后端引用、分配器和锁；Source 不提供 UI 或公开 API。PVE cluster 只是一项观测事实，发现的其它节点只能生成待接入 Host，不能代替逐台 Enrollment 和 Node 身份验证。

## 组件职责

### Manager

- 提供同源 Web UI、`/api/v1` 和受鉴权的实时事件流；
- 管理 principal、Owner、Plan、policy、Host、Server、Binding 和内部 Source；
- 在数据库事务中创建幂等 Operation、资源锁、reservation、Audit 和 outbox event；
- 按 global、内部 Source、Host 和 method 上限调度 Operation；dispatcher 的实际处理表决定扫描类型，队列按创建时间与 ID 的稳定游标分批推进并循环，受阻任务不遮挡后续 Host 的任务；
- 启动时 reconciliation，Host lease 与运行期共用有界并发检查；不可达 Host 保持只读及原 Operation 锁，sending 投递转为 uncertain，其他 Host 和 Panel 可继续就绪；
- 拉取 Node Meter outbox，写入 Usage Ledger 并汇总 Usage Cycle；Host 不可达时只延后拉取。

Manager 不直接访问 PVE HTTP API、远程 libvirt socket或宿主机 shell。

### Node 控制通道

每台 Node 使用独立 Ed25519 客户端证书主动连接 Panel 的控制监听。Panel 内部 CA 只签发逻辑控制身份；运行时同时校验证书链、HostID、installation ID、证书指纹和 Host lifecycle。通常只有 active 指纹可建立 lane；轮换期间唯一 pending 指纹也可回连，只有新指纹实际建立 control lane 后，Panel 才在同一事务将其切为 active 并吊销旧指纹。

打开每个逻辑 RPC 前，Panel 重新核对该 lane 的持久化身份授权，防止撤销前开始的握手在断开操作之后才完成注册。已受理的 Node Operation 保持自己的执行生命周期。

一个 gRPC `ClientConn` 上维持 `control`、`meter`、`console`、`release` 四条双向 stream。每条 stream 只复用同类的有界逻辑 channel，避免 Console 或 release 的背压饿死 unary control。业务内容仍使用带 deadline、大小上限、typed method 和结构化错误的 Node protocol；传输层不提供 exec、shell、raw path 或通用 byte tunnel。

原生 gRPC 使用 TCP 上的 HTTP/2，不使用 UDP/QUIC，因此封锁 UDP 不影响连接。HTTP/1.1 不能承载原生 gRPC 双向 stream，系统不提供 HTTP/1.1 降级。

### Node Daemon

Daemon 是 Host 上唯一的持久特权执行者。它拥有：

- installation ID、profile、release slot 和静态 release capability 上限；
- controller lease；
- durable Operation journal 和本地 typed resource lock；
- Provider Driver；
- Meter SQLite（source checkpoint + append-only outbox）；
- 限时、按 purpose 绑定的 DataTransfer listener。

`virtoka-node` 只从 installer 写入的持久身份与 release 配置启动，不接受一次性配对码或 `--init-*` 参数。
要求 root 的 `virtoka-node-cli` 承载一次性本机管理命令；两个入口共享同一签名 artifact 的硬链接，避免独立
版本和回滚状态。固定 profile 的本机依赖初始化由幂等的 `virtoka-node-cli init` 完成；首次手动接入和失联证书修复由 `virtoka-node-cli pairing` 完成，成功后仍回到同一个 Daemon 契约。

在调用 Provider 前，Daemon 先持久化 Operation ID、input digest、Binding generation 和 intent。相同 ID 与摘要返回已有状态；相同 ID 不同摘要冲突；不同 ID 也不能绕过同一资源的 active lock。

Daemon、Operation 和 stream 有不同生命周期：Daemon context 负责整体关闭；已接收的 unary Operation 不依赖当前 gRPC lane，断线后仍在原 request deadline 内完成并落 journal；Console、Meter pull 和 release upload 等 stream 只属于当前会话。Panel 或网络不可达时，四条 lane 各自退避重连，不停止 Daemon、Meter、journal reconciliation 或已授权 DataTransfer。Daemon 关闭会取消仍在执行的 Provider/DataTransfer 工作，并等待 worker 把可恢复状态落盘后退出。磁盘中的控制身份即使已过期也只作为可校验的历史本机身份加载，TLS 握手仍拒绝过期证书；因此证书过期会让 Host 保持离线和重连，而不是杀死本地 Meter/journal。

release capability 表示该 Node 二进制能实现的方法上限，写入签名 release 身份；Provider probe 表示此刻本机 PVE/libvirt 可用的子集，写入 Host/Provider 投影。首次启动和普通重启只读取静态 release 契约，不访问 Provider。动态能力减少立即收窄 dispatch，新增能力只有成功 probe 后才开放；临时 Provider/网络故障只标记 degraded/stale，不退出 Daemon。

Panel 每轮以有界并发和逐 Host deadline 实际续租，不把缓存的 expiry 当作连通性证明。单个 Host 续租失败只关闭该 Host 的远端 dispatch 与 Meter ACK；其他 Host 和平台本地管理继续工作，Node 仍以本地 lease 校验作为 privileged RPC 的最终权威。只有 lease monitor/平台存储本身故障才关闭全局写入口；restore takeover 则更严格，所有必需 Host 完成接管前始终保持全局 maintenance。

Meter source 同步由单个后台轮询器负责，启动后立即执行；单台 Host 的计量同步超时不作为 Panel HTTP 启动失败条件。Usage pull 在入账前注册批次携带的 source 事实，不依赖同步轮询先完成；Server 激活与用量确认仍要求各自的计量完整性证据。

### PVE Driver

PVE Driver 随 `pve` profile 构建，只调用本机固定 `pvesh --noproxy` API path 并解析 JSON。Panel 不接收 PVE token/password，也不直接访问 PVE HTTP API。能力来自 API schema 和 endpoint probe，不来自版本号分支。protected secret 只能进入专用 stdin/fd adapter，不能出现在 argv、environment 或日志中。

### Native QEMU Driver

Native Driver 随 `native_qemu` profile 构建，通过本机 libvirt `qemu:///system` 管理 domain、volume、network 和统计。只接受 typed DTO；libvirt 无法表达的单项能力才允许有窄 QMP adapter。

平台业务模型不保存或接收可编辑的 libvirt XML、QEMU argv 或 hook。`NativeConfigRevision`、HTTP 与
canonical manifest 使用 JSON，Node RPC 使用经 gRPC 双向流传输的版本化 JSON frame，Panel/Node 启动配置使用 TOML；只有在
libvirt、nwfilter 或 cloud-init 边界才由窄 codec/generator 读写上游要求的 XML/YAML。接管时无法安全
类型化的上游片段作为受保护 Provider manifest 保存，不能通过通用编辑框绕过权限、路径和能力检查。

PVE StoragePool 与 Native StorageLocation 是不同的 Provider 事实：前者由 PVE inventory 自动建立稳定引用，
可用性、content 和容量始终跟随 PVE；后者是管理员确认且由 Node 固定 mount identity 的路径边界。`ObjectEndpointRevision` 只描述
可传输对象的端点；`BackupRepositoryRevision` 额外拥有备份能力、凭据和保留语义；
PBS 只属于后者。可断点大对象复制属于 `DataTransfer`，Native hybrid migration 属于独立
`LiveMigrationSession`，不能因为都传输数据就共用一个状态机。

VM 备份统一以“备份空间”（`BackupRepository`）为目标，创建与计划只选择空间 ID，不区分本地与远端备份模式。
目录、外部挂载、对象协议和 PBS 是空间的存储属性。备份固定引用创建时的空间版本，恢复使用该版本定位原对象。
Native 允许备份目录与 VM 磁盘共享文件系统，临时副本与最终归档的容量按实际挂载合并计算；挂载身份变化仍拒绝读写，不能落回未挂载目录。

Native Host topology 由 netlink 构建并精确读回，完整 topology 与 digest 只在 Node 确认成功后写入
`AppliedHostState`。普通业务网络不能接管已有地址或路由。显式管理网络事务先把原物理链路与
before/after topology 写入 Node journal，再移动地址和上联；随后必须用独立 TLS handshake 证明新的
Panel control path 可达。确认决定先持久化，之后才提交 `AppliedHostState`，因此确认前崩溃必定回滚，
确认后崩溃则完成提交，不存在靠进程内 timer 猜状态的窗口。

Native Node 启动在恢复 VM onboot 前读取 `AppliedHostState`，恢复完整 topology、fail-closed base rule
和最后 committed 的 `EffectiveNICPolicy`。平台基线与紧急封禁的拒绝规则先于运营商和租户防火墙执行。
网络、宿主机或实例网卡、租户各层的允许规则只在本层生效。限速取最小有效值，任一层要求断网即断网，
双向用量计数始终独立。内核读回不一致时 Node 不发送 READY，也不启动无法附着完整策略的 VM。

Native 和 PVE 共用紧急封禁任务。每台 Host 的快照按封禁块保存规则、绝对到期时间和端口索引，独立于 Native 网卡配置和 PVE 地址授权。Node 在 `bridge virtoka_emergency` 中按端口执行，PVE 同时匹配网卡 MAC。相同范围的规则共享端口集合，每个封禁块独立计时。Native 按网卡和规则在首次命中时创建计数器。Node 重启恢复已提交的快照，内核按剩余有效期自动解除封禁。

Native 网卡变更携带目标与回退两份完整策略。设备写入前先应用目标，明确拒绝时应用更高代次的回退策略。
PVE 创建、重装和跨平台迁入时校验目标 Guest 的防火墙和地址集合。单张网卡变更只同步该设备对应的
`ipfilter-netN`，不重放其他 Guest 或网卡的规则。两种后端都在撤权确认后释放 IPAM 分配。

流量额度是 Node 本地闭环：Panel 只下发已固化的周期、额度和 Host 策略；Node 每 20 秒读取累计 counter
判定阈值，直接调用本机 Provider 幂等应用或解除限制，并把结果事实投影回 Panel。Panel 保存较粗的不可变
Usage Ledger 用于展示、确认和导出，不创建远端限速 Operation，也不参与限速时效。

### 授权、放置与商业激活

- Group 是用户协作边界，不是 Owner 或用量归属主体。最后可用 owner 被安全 suspend 时，Group 原子进入
  `owner_unavailable`，冻结成员、角色和委派写入；历史行不被批量改写，现有委派仍逐次校验 principal、
  Owner、Membership/Delegation generation 与 Server 状态。
- Host probe 保存 KVM、security driver、cgroup、QEMU 用户、存储和网络等具体能力。调度按套餐、架构、
  Provider、容量、镜像、网络和存储的实际约束选择 Host，不把探测结果折叠成可编辑等级。
- `UsageReadiness` 只判断 Entitlement/Usage Cycle 能否激活。每张计入套餐额度的 NIC 都有可信
  MeterSource 与 baseline 后才为 `ready`；`blocked` 不复制 Server lifecycle，也不停止既有 VM。
  新服务首次激活时记录各 NIC 的首个持久基线作为计量起点，商业账期继续以 Server 创建时间为锚点。
  计量源更换后仍从原计量起点检查覆盖。
- 管理员对 Host 默认、内部 QoS、安全策略和规范化的变更必须经过 typed change plan、Operation 与
  append-only Audit。用户端只返回已经 committed 的基础资源、产品权益和可执行 action，不暴露 pending
  内部参数，也不要求用户确认管理员变更。

### Meter 与 Usage Ledger

Meter 每 20 秒用一次 netlink dump 读取所有活动 NIC 的累计字节，每分钟批量保存 checkpoint 和压缩历史，每 5 分钟写入带 sequence、epoch 和 checksum 的传输记录。source 只有 `active` 与 `ended` 两种持久状态。创建和正常终止时，边界记录与 source checkpoint 在同一 SQLite 事务内提交。

周期边界有独立定时器。容差内的实测值作为两个周期共用的边界。错过窗口时，保留原 source 和 epoch，分别保存边界前最后一次和边界后第一次实测值。旧周期算到前一点，新周期从后一点开始，跨界增量无法归属。

同一次宿主机开机期间，Node 升级或回滚后沿用 SQLite 中的 source 和 epoch。网卡与内核计数器连续时，
恢复后的累计读数包含进程退出期间的流量。

Manager 在同一个 Usage Ledger transaction 中幂等写入粗粒度 record、推进每个 `UsageCycle/MeterSource` 的累计投影并更新周期总量，事务提交后才 ACK 连续 sequence 前缀。Node 在写入时按批次压缩记录。ACK 推进水位，已确认的块保留在原处，Panel 从旧备份恢复后可按原 sequence 重放。1 分钟历史和已确认记录最多保留 90 天，并受独立容量上限约束。读取当前额度只访问累计投影；finalize 和审计仍可从保留的粗粒度绝对 counter 与边界重算。Panel/控制网络断线不影响 Node 采集，重复 pull/ACK 不会重复统计，缺口不会被补零或 RRD 估算掩盖。

同一批回放含有旧计量源的终值和新计量源的基线时，Panel 先入账可验证的序列前缀，再关闭旧源并接续新源。
活动源的期末记录尚未回放时，周期保持 `closing`。收到边界窗口后的计数器，或确认该窗口内的持久化记录已经回放后，Panel 汇总已取得的读数。
收到仍在役 Node 的终值丢失证据后，Panel 先回放该 Node 已持久化的记录。

Panel 原始记录窗口默认为 35 天；更老的中间样本压缩为校验和保护的小时/日 delta，未结算周期保留精确边界和每个 source 已采用的首末读数。周期允许 1–12 个日历月，结算使用已有的绝对 counter 差值。
Hybrid 迁移先把源 Node 的细粒度周期累计量持久化为目标 Binding 的 quota carry，再切换 Binding；目标 Node
从该值继续本地额度判断。carry 持久化后，Panel 显式命令源 Node 退出旧 Binding 的额度控制权。

用量周期绑定稳定的 `ServerID`。重装、后端重建和迁移更换计量源，周期累加各代计数器可核实的差值。缺少可用读数的区间跳过，周期按已有用量自动结算。

关机、重启、销毁、重装和救援退出的请求或 Operation 锁不构成停机证据，预检不提前结束计量源。Node 在操作期间继续采样，包括操作失败、结果不明及 Daemon 重启后的仍运行区间。停机后的计量终值不可读时保存 incomplete；不能将操作前的快照标为完整 `server_stop`。冷迁移在源端确认停止后关闭旧计量源，再推进目标准备。

单一 MeterSource 无法取得边界时只关闭该 source 为 `incomplete`，不污染同一 Host 的无关 Server。outbox 容量耗尽等流级完整性故障保持 sticky；完整 ACK 前缀排空后，Node 关闭所有活动 epoch、持久化恢复标记并建立新 epoch，Panel 将损失封口为有起止时间的诊断记录。

## 控制流

### Host Enrollment

默认 SSH 路径：

1. Manager 只探测 SSH host key，管理员带外核对并确认。
2. 管理员提交一次性 root password/private key；它只存在当前进程内存。
3. Manager 根据 profile 与远端架构执行固定支持矩阵；Native/ARM64 还要求本次请求显式允许实验性支持，PVE/AMD64 与 PVE/ARM64 都使用稳定 Enrollment 层级并由 PVE API probe 收窄实际能力。
4. Manager 在固定 host key 下上传包内精确 profile artifact 和 installer。
5. 远端校验 release signature、版本、digest、size、OS、architecture、profile 和 support tier，再运行固定 installer。
6. Manager 为该 Host 签发一次性安装用控制证书；installer 创建 installation ID、Node service、控制证书目录和只允许固定 `restart` 的 SSH maintenance forced command。
7. Node 主动建立 mTLS gRPC control lane；Manager 校验 HostID、installation ID、证书指纹并完成 hello/capability 验证后，才激活证书、将 Host 标记为 enrolled 并丢弃 bootstrap credential。Native Host 的创建默认值若不被本次 capability 支持，则在同一 enrollment 事务内按精确 machine capability 初始化。

任一步失败都不会保存 bootstrap credential，也不会自动接受新 host key 或改走 PVE token。

手动备用路径不建立第二套 Enrollment 状态机：管理员为无法从 Panel 入站 SSH 的 pending Host 下载包含同一
签名 release 和 installer 的 Host 专属包，再显式开启唯一的 5 分钟进程内配对窗口。Node 本地生成
installation ID、Ed25519 key 和 CSR，通过 exact HTTPS origin 交换公开证书并启动同一个 Daemon。Panel
复用第 7 步的 exact mTLS lane、hello、Provider probe 与 health 校验完成原事务。package 与数据库都不保存
code 或 Node 私钥；取消、超时和 Panel 重启只关闭窗口并吊销未激活证书。

### 控制证书轮换

每轮按 Host ID 稳定游标遍历全部候选，分批并发续期；前批离线或持续失败的 Host 不阻止后批被检查。

Panel 每 6 小时扫描一次，Host 证书进入 30 天窗口后通过当前 control lane 请求 Node 生成并持久化新的 Ed25519 私钥和 CSR。Panel 只签名 CSR并保存公开证书、key fingerprint 和 pending 状态，不接收私钥。Node 原子替换单一 identity bundle 并本地重启；新 pending 指纹回连后 Panel 才提交 active 切换、Audit 并断开旧会话。CSR 已生成、证书已签发、Node 已安装、响应丢失或任一进程退出都从同一 pending 记录继续，不另猜一张证书。

若证书已过期、丢失或损坏，自动续期通道不再可用。有入站 SSH 时，管理员使用有权 API token 或近期认证浏览器会话显式提交一次性 root SSH credential；Panel 通过已固定的 Ed25519 host key 上传当前受签名 release 中的 installer，以独立 `repair-control` 模式修复。没有入站 SSH 时，管理员开启同一短时配对窗口并在 Host 控制台运行 `virtoka-node-cli pairing repair`；Node 生成 repair key 和 CSR，不依赖旧 leaf 可读。两条路径都只核对既有 profile/installation ID、原子替换同一 CA 下的新 leaf bundle 并重启现有 service，不升级 Node、不探测 Provider、不改 journal/Meter SQLite，也不允许 CA re-anchor。旧 active 在 exact pending fingerprint 回连前保持数据库 active；回连后才以同一事务切换指纹并写 Audit。

Panel server certificate 使用同一私有 CA、保留本机 Ed25519 server key，并在 30 天窗口内原子续签公开证书。TLS handshake 动态读取当前证书；gRPC 连接最长 24 小时，因而会在旧证书到期前使用新证书重连。CA 轮换仍是显式运维，不伪装成普通 leaf renewal。

### Operation

1. HTTP 层完成认证、授权、revision、state、capability 和 idempotency 校验。
2. 单一事务写入 Operation、reservation/lock、Audit 和必要 outbox event。
3. dispatcher 取得 durable queued Operation，并通过当前 controller lease 调用 typed Node RPC。
4. Node durable 写 intent 后调用 Provider，保存 provider task ref 和终态。
5. 控制 lane 断开不会取消已接收的 unary Operation；Node 重连后 Manager 按 Operation ID 查询。执行或资源归属尚未确认时进入 `uncertain`，保留必要锁且禁止自动重放；普通电源、改密等动作确认执行结束后，结果无法证明可用失败终态释放占用，不标成功。
6. Retry 创建新 Operation 并引用旧 Operation；标记已处理只记录处理时间。

### Inventory 与配置

- PVE：Provider 当前配置是事实来源；Manager 保存投影、revision、Binding 和 drift 事件。
- Native：平台不可变 `NativeConfigRevision` 是期望状态；Node 保存并分别上报 persistent/live observed state。

公共 Service 只抽象真实共享语义。QEMU CPU、machine、balloon、disk attachment 与 VirtIO queue 使用同一
typed hardware policy；PVE 和 libvirt driver 只在 Node 边界翻译调用并校验 capability。精确 Native
machine ABI、PVE VMID/digest 和 LXC 配置保留各自 typed shape，不泄漏到公共 QEMU 编辑器。

### 数据面

自定义 Catalog source 是平台级加密事实，Panel 登记时以 HEAD 验证公开 HTTP(S) 地址和文件
类型。默认订阅读取部署配置，手动订阅使用管理员导入的地址和公钥。Panel 按源验证 Ed25519 签名与 sequence，以 `(subscription_id, upstream_key)` 标识镜像。新增摘要追加 ImageRevision，订阅状态和目录变更在同一事务内生效。同步失败保留最后一份已验签目录，不影响 Panel readiness。

首次使用或显式预热时，Panel 在统一 ImageCopy 模型中为每个目标存储建立独立 Operation。目标 Node
通过限时 OperationSecret 取得 source，直接下载到 PVE StoragePool 或 Native StorageLocation，并在 Driver
边界验证 SHA-256、字节数和格式。PVE 共享池由 Panel 选择一个具有访问权与必要 capability 的
Host 执行；该 Host 不成为副本身份的一部分。Panel 不保存或代理镜像字节，Host Enrollment 不触发镜像
下载。依赖副本的 Server Operation 在副本 ready 前保持 queued。

Panel 为其它对象传输只传 DataTransfer manifest 和一次性授权。Backup 和冷迁移对象由 Node 直连 ObjectEndpoint/BackupRepository/目标 Node；连接必须绑定 Operation、Host、object、内容约束和 expiry。镜像导入始终绑定大小上限，可选绑定预期 digest，并在成功后记录实际 size 与 digest；其余传输绑定精确 size 和 digest。已授权的 Node-to-Node 传输同时受总生命周期和逐帧空闲 deadline 约束，由 Node 按持久化 offset 退避重试；暂时断网和黑洞连接都不是 terminal failure，授权到期才终止。目标端完成 digest 校验并持久化成功后是传输权威事实，最终 ACK 丢失由 Manager 显式收敛源端。Live/hybrid migration 使用独立 `LiveMigrationSession` 和受控 libvirt data-plane。

不可信 Native BackupRepository 的长期 key 只以 credential-keyring 密文存在于 Panel。
durable Operation payload 与 Node journal 都不保存该 key；dispatch 时以 purpose-bound
OperationSecret 注入，Node 完成 manifest 与全部分块认证后，Panel 才在同一事务擦除 secret。
Node 重启后的无密钥 reconciliation 只能确认已发布事实，不能新建、猜测或降级为明文备份。

## 单一事实来源

| 事实 | 所有者 |
| --- | --- |
| User、Owner、Plan、policy | Panel PostgreSQL |
| ServerID、Binding history、Operation、Audit | Panel PostgreSQL |
| PVE 当前配置与 task | PVE local API |
| Native desired config | Panel `NativeConfigRevision` |
| Native observed config | Node/libvirt |
| Group/Membership/Delegation generation | Panel PostgreSQL |
| UsageReadiness | Panel PostgreSQL；由可验证的 MeterSource 与 baseline 推进 |
| 宿主机网络和 Native NIC policy | 网络配置由宿主机持久化；Node `AppliedHostState` 保存最后验证的 NIC 策略 |
| 已接管长任务 | Node journal，Panel 保存平台状态与引用 |
| 高频采集 head、最新 checkpoint 与未 ACK 计量 | Node Meter SQLite |
| 已 ACK 粗粒度绝对 counter、精确边界与周期累计投影 | Panel Usage Ledger |
| release 更新阶段 | root-owned update journal |

跨边界状态不靠“最后写入者赢”合并。冲突、缺失和部分成功必须进入明确状态。

## 故障边界

- Panel 退出：VM 继续运行；Node 继续已接管任务和本地 Meter；恢复后从中央 ACK 续拉。
- 控制网络断开：只结束当前 stream；Node 本地采集、journal reconciliation 和已接收的 unary Operation 继续，不等同于 Provider 失败。
- Node Daemon 退出：取消并等待本进程 worker，从 journal、Provider 和 Meter SQLite 恢复；普通重启不依赖 Provider 在线，也不重放接收结果未知的写 intent。
- Host 断电：observed state 变 stale；计量 interval 可能 incomplete；不伪造终态。
- Provider 部分成功：只清理由当前 Operation 明确拥有的临时资源，危险结果不明时保持锁。
- Panel 更新未完成：保持 maintenance/update_incomplete；Panel 成功后，Node 更新失败保留更新记录，不影响控制面可用性。

详细合法状态见 `docs/state-machines.md`，逐故障恢复动作见 `docs/recovery-matrix.md`。

## 代码组织

目录按运行端所有权和共享能力组织。`cmd` 保留可执行程序入口；`internal/panel`、`internal/node` 分别装配应用、管理资源生命周期，其子包提供具体能力。共享包不依赖这两个应用包，Panel 与 Node 的生产包也不互相依赖。

```text
cmd/
├── virtoka/           Panel 进程入口、信号与退出码
├── virtoka-node/              Node/本机 CLI 进程入口、构建版本
├── virtoka-release/           签名发布工具
├── releasever/            发布版本工具
└── http-contract/         HTTP 文档与跨语言契约检查
internal/
├── panel/                Panel 命令、依赖装配与关闭
│   ├── api/              HTTP 安全边界与逐级路由装配
│   │   ├── router.go     health、v1 挂载与共享能力注入
│   │   ├── health/       存活和就绪检查
│   │   └── v1/           版本化资源路由
│   │       ├── auth/     登录、MFA、会话与账户操作
│   │       ├── hosts/
│   │       │   └── id/   /hosts/{hostID}
│   │       │       └── network_components/
│   │       ├── servers/
│   │       │   └── id/   /servers/{serverID}
│   │       │       ├── backups/
│   │       │       ├── volumes/
│   │       │       └── network_interfaces/
│   │       ├── console/
│   │       │   └── id/   /console/{consoleID}
│   │       └── …         其余公开资源及其参数层
│   ├── routing/          Kit 路由的公共 HTTP 契约
│   ├── httpboundary/     请求身份、JSON、错误响应、审计、Cookie 与限流原语
│   ├── httpresource/     跨路由资源授权、HTTP 视图与共享命令处理
│   ├── consolestate/     Console 票据、reservation 和并发计数
│   ├── auth/             身份认证、会话、MFA、API token
│   ├── control/          多对象操作、授权及事务协调
│   ├── store/            PostgreSQL 领域存取与事务
│   ├── database/         连接池、迁移、数据库备份恢复
│   ├── config/           Panel 配置
│   ├── security/         密码与认证密钥算法
│   ├── startup/          启动恢复与写入口 gate
│   ├── dispatch/         Operation 调度与迁移协调
│   ├── nodeclient/       Panel 发起的 typed Node RPC
│   ├── enrollment/       Host 接入、配对与证书修复
│   ├── controlrenew/     控制证书续期
│   ├── hostsync/         Host 租约与状态同步
│   ├── imagecatalog/     镜像目录配置、验签与同步
│   ├── notification/     通知投递
│   ├── reversedns/       反向 DNS 更新与清理
│   ├── accounting/       用量周期结算
│   ├── metersync/        Meter outbox 拉取与确认
│   ├── metricsync/       图表指标持久化
│   ├── usagepull/        用量状态拉取
│   ├── operationalmetrics/ 运行指标
│   ├── backupschedule/   备份调度
│   ├── workers.go        后台任务调度、Rescue 到期处理与数据清理
│   ├── transfercleanup/  传输资源清理
│   ├── backup/           Panel 状态备份与恢复
│   ├── update/           Panel 更新执行与 slot 切换
│   ├── updatecontrol/    持久化更新命令与状态
│   ├── releasefeed/      发布源获取与解包
│   ├── releaseupdate/    Node 批次更新调度
│   ├── processlock/      Panel 状态目录进程锁
│   ├── webapp/           前端静态文件服务
│   └── webtls/           HTTPS 证书加载
├── node/                 Daemon、supervisor、本机管理与驱动装配
│   ├── rpc/              RPC 执行、授权、journal 协调
│   ├── state/            本机身份、journal 与资源锁持久化
│   ├── meter/            本机采集、额度与 SQLite outbox
│   ├── update/           Node 更新状态与 supervisor
│   ├── provider/         宿主机驱动契约
│   │   ├── pve/          PVE/pvesh 适配
│   │   └── native/       libvirt/QMP 适配
│   ├── dataplane/        大对象传输会话
│   ├── migrationplane/   实时迁移会话
│   ├── imagecontent/     镜像内容处理
│   ├── objectstore/      对象存储访问
│   ├── pbsrepo/          PBS 备份仓库访问
│   ├── linkstats/        本机链路计数
│   └── transferfile/     驱动共用的传输文件操作
├── domain/               两端共享的领域对象与不变量
├── nodeproto/            Node wire DTO、方法与协议约束
├── nodecontrol/          双端 mTLS gRPC lane 与连接注册
├── nodepair/             HTTPS 配对协议与本机客户端
├── controltls/           控制证书与身份校验
├── nicpolicy/            两端共用的 NIC 策略编译
├── nativefilter/         Native filter 识别与校验
├── release/              签名 manifest、artifact 与 bundle
├── backupcrypto/         备份对象加密
├── credential/           credential keyring
├── outbound/             出站 HTTP 安全策略
├── systemdnotify/        systemd 通知协议
└── version/              构建版本与兼容的 ldflags 注入点
db/migrations/            PostgreSQL/TimescaleDB 单向迁移
web/                      管理端和用户端 UI
```

组织方式参考 [Go 服务端模块布局](https://go.dev/doc/modules/layout)、[Nomad 的 client/server 运行端划分](https://github.com/hashicorp/nomad)和 [Prometheus 的职责子系统组织](https://github.com/prometheus/prometheus)。目录名和包粒度由本项目的调用者、状态所有者及封装收益决定；不引入统一的 Service/Repository 层，也不把无关任务合并为工具包。

Go 同包代码按领域或操作分文件。Panel 的 `command.go` 负责命令分发，`serve.go` 负责运行时装配与关闭；初始化、数据库、备份和发布命令各自组织。Node 的 Daemon、supervisor、配对、重置和移除流程分别组织；入口将构建版本传入 Node 应用，不另设可变全局版本。构建路径仍为对应的 `cmd` 包。

Panel API 使用 EiluneKit `routes.NewHandler` 构建标准 HTTP handler，由 Kit 创建并管理 chi。`internal/panel/api/router.go` 组合 health 和 v1；每个路由目录的 `Routes` 构建本地 Blueprint，通过 `Include` 组合直属子模块，并构造一次只持有所需依赖的本地 handler。非空前缀以 `/` 开头且不带尾斜线；集合端点使用空路径，组合后的最终路径必须非空。v1 默认要求认证，登录、MFA enrollment 和 Node pairing 的公共入口显式声明。资源集合与参数层分开，复杂子资源继续分组，简单叶子操作留在该层文件中；URL 中的连字符在目录名中写作下划线。

业务文件用 `xxxRoute` 声明局部方法、路径和契约，用 `xxxHandler` 处理请求，Input/View 放在对应注册函数之前。`routing.Describe` 在最终路径上补齐公共契约；API 入口为受保护路由附加项目认证，并由 Kit 检查认证标记。全局安全链通过 `HandlerOptions.Middleware` 装配，失败响应显式注入。启动时从 GET 派生必要的 HEAD；API 路径边界在匹配前处理规范化和编码段，在端点执行前恢复原始 URL 与解码后的参数，不在业务 handler 中重复处理。公共请求身份、Cookie、JSON 和错误语义归 `httpboundary`；跨资源复用的授权和投影归 `httpresource`，局部类型与小函数留在对应路由包。Operation 的管理员和客户投影直接编码，联合 schema 不参与运行时编码。

HTTP 根入口创建一次 Console registry 和 create/connect 共用的 limiter，同时注入票据创建与连接子树。`consolestate.Registry` 维护票据 timer、一次性 claim、session/principal 绑定、reservation 和并发计数；连接 handler 负责 relay、授权复查及关闭记录。登录、MFA、recovery 和 API token limiter 由 auth 模块构造，Node pairing limiter 由 pairing 模块构造。子模块不接收根 `api.Server`。

应用服务由 Panel 根入口构造，通过 `api.Dependencies` 注入。简单 CRUD 可直接调用 Store；需要幂等、审计或多对象协调的操作保持现有业务事务边界。不为每个端点增加转发函数、接口或 Service，也不因文件大小建立新包。后台任务保留各自的调度、取消和故障处理边界，由 Panel 根入口统一启动与关闭。

Node 根入口按 build tag 选择 `provider/pve` 或 `provider/native` 的具体驱动，驱动依赖父级 `provider` 的契约。这里允许根入口直接引用具体驱动：让 `provider` 反向导入驱动会形成环，而增加一层只转发构造函数的包没有封装收益。普通依赖仍保持单向、无环。

HTTP 根入口持有一份 `httpboundary.Responder`，统一提供 Store、Logger、错误响应和审计能力，路由子树通过这个共享实例访问 Store 和 Logger。资源授权能力使用同一个 Store。

`cmd/http-contract` 从业务 Blueprint 读取公开路由，使用 `docs/http-routes.txt` 核对公开方法、URL 与鉴权，再生成和校验 OpenAPI、TypeScript 与 API 文档。服务通知入口为 `/api/v1/notices`、`/api/v1/server-notices` 和 `/admin/notices`。通知的持久化命令 scope、审计事件及数据库结构独立于路由组织。

## 设计边界

- 一个部署只运行一个 active Panel 和一个 PostgreSQL 数据库；不支持多个 Panel 共享写入。
- 只支持文档列出的 OS/architecture/profile 和 capability。
- 性能承诺以 `docs/capacity.md` 的实测验收条件为准。
