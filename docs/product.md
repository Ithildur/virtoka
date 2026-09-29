# Virtoka

**Virtual servers. Solid ground.**

虚拟服务，坚实根基。

服务通知覆盖计划维护、一般消息及手动发布的 abuse 消息；支持单 VM、筛选后多选 VM 和 Host 范围。用户本地已读是设备展示偏好，重要通知可禁止持久化已读；它不代表服务端确认或案件处置。详细边界见 [服务通知](notices.md)。

## 定位

本产品是面向商业 VPS 运营的单控制面平台，统一管理 PVE 与原生 QEMU/KVM 宿主机。平台负责身份、Owner、套餐、自助权限、编排、任务、审计、流量额度和超额处置；每台宿主机上的 Node 负责执行和观测。

首个正式形态只有一个 active Panel，使用 PostgreSQL 保存控制面事实，并强制使用 TimescaleDB 管理指标与粗粒度用量记录。数据库可以部署在本机或受控的独立主机，但不支持多个 Panel 共享写入。Panel 停机不应影响已运行的 Server，Node 在断联期间继续执行已接管的 Operation 并持久化计量记录。

## 用户与角色

- `administrator`：平台、宿主机、用户、套餐、用量和发布管理。
- `operator`：日常资源操作、故障处理和人工恢复，不管理根信任。
- `support`：查看用户资源并执行被授权的低风险支持动作。
- `viewer`：只读运维视图。
- `user`：只访问属于自己的 Server，并受当期 `SelfServicePolicy` 限制。

首个管理员由安装流程创建，但身份、资料、登录、MFA 和权限都使用普通 User 模型。默认资料为邮箱 `admin@admin.admin`、姓 `admin`、名 `admin`；邮箱是唯一登录标识。安装只建立密码凭据，首次登录时可配置 MFA，或经重复确认后继续。该账户不映射到 PVE 用户或节点 SSH 用户。

## 核心领域

### Host

Host 是产品中的一级计算资源，对应一台实际物理宿主机。每台 Host 独立注册并固定 installation ID、Node profile 和专属 Ed25519 mTLS 控制身份；SSH 接入的 Host 另有独立 bootstrap/maintenance trust。PVE cluster 内的每个节点都必须独立注册，不能依赖单个跳板节点。

数据库内部为每台 Host 创建一个一对一的 Source，用于隔离凭据、后端引用、分配器和操作锁。Source 不是产品资源，不提供导航、独立创建流程或公开 CRUD API。PVE cluster 也不是产品资源；首台已接入 PVE Host 发现的其它节点仅作为批量接入候选，每台候选仍需独立完成 SSH 指纹确认或手动配对并安装 Node。

### Server

Server 是平台分配的稳定商业资源身份。原生 domain 重建、重装、PVE/Native 迁移、显式 rebind 和跨后端冷迁移均保持
`ServerID`。Binding 单独记录后端标识和 Host 位置；位置变化不转移或重建 Owner、套餐、权限和用量周期。

Server 的状态维度互相独立：

- lifecycle：`provisioning`、`active`、`destroying`、`deleted`、`error`；
- administrative state：`enabled`、`held`；
- suspended：后端已保存的暂停策略；
- observed power：`running`、`stopped`、`paused`、`unknown`。

`held` 是单个 Server 在 Panel 侧的维护冻结，阻止新的普通业务自动任务和危险操作；已受理的 Operation、
Node 已授权的本地策略、onboot 和救援到期收尾继续执行。它不冻结 Guest 或宿主机，也不撤销已有执行授权。
`suspend` 暂停 QEMU Guest 并阻止 Host 重启后自动开机；`unsuspend` 恢复暂停的 Guest，已关机的实例保持关机。暂停策略与实际电源状态分别读回，不暗中结束用量周期。LXC 不提供暂停能力。

Server 的 `held`、整台 Host 的 `maintenance` 和平台更新期间的维护模式分别作用于不同范围。
计划维护公告只通知受影响用户，不自动设置这些状态。

### ServerBinding

ServerBinding 记录 Server 当前在宿主机后端中的定位，并保留不可覆盖的历史：

- PVE：内部 Source、Host、guest type、VMID、generation、incarnation；
- Native QEMU：内部 Source、Host、libvirt domain UUID、generation、incarnation。

公开 API、授权、用量和 UI 路由只使用平台 ID。backend ref 仅在授权的技术详情中出现，不能作为 Owner 或用量身份。

### Plan 与系统镜像

`PlanRevision` 是不可变的商业契约，定义资源额度、每张网卡的 IP 配额、流量周期、常规带宽、自助权限、可安装系统和可挂载 CD/DVD。未限定可用区的套餐适用所有可用区。管理员创建实例时选择套餐、宿主机、存储和网卡地址池。待安装实例在创建时预留计算容量、存储和地址。所有者从套餐允许的系统中选择镜像，首次安装使用已预留的资源。管理员取消待安装实例时释放预留。操作受理时固定实际镜像版本与资源快照，历史操作继续使用原先记录的交付配置。可选 IPv6 资源不足时，实例可以使用 IPv4 创建。Host 网络策略定义额度计入方向、预警阈值和超额动作。

Owner 和 Plan 都以带生效区间的 assignment 绑定到 Server。转移 Owner 和更换套餐在受理时生效。换配保留本期已用流量和结束时间，后续周期使用新套餐的周期长度。

### Operation

Operation 是所有可见副作用的 durable 事实。HTTP 重试、gRPC lane 重连或进程重启必须回到同一个 Operation，而不是再次执行。PVE UPID 和原生节点任务 ID 只是后端任务引用。

执行是否结束或资源归属尚不明确时，Operation 进入 `uncertain`，继续查询。普通电源、改密等动作已确认执行结束但结果无法证明时，以失败且结果未确认结束并释放占用，允许提交新操作；不能重投旧密码或把未知结果标为成功。删除、迁移等仍有资源归属冲突的动作保留对应锁和专用恢复入口。网络断开本身不证明任何终态。

### Meter 与 Usage Ledger

Node 对每张活动 Server NIC 分别读取累计 ingress/egress `uint64`，以 20 秒内存采样、1 分钟 SQLite 压缩历史、5 分钟 append-only 传输记录的节奏独立运行，再由 Panel 按 ACK 幂等拉入粗粒度 Usage Ledger。ACK 推进已入账序列，Node 在保留窗内保存原记录与 source 事实供重放。Panel 在入账事务内同步维护周期累计投影，当前用量和额度判断不扫描原始记录；最终确认仍可由绝对 counter 与精确边界复算。Network 的流量计入标记只影响套餐额度统计；图表 Mbps 与用量记录分表、分保留策略，RRD、展示值和估算值不参与额度计算。

Usage Cycle 固定引用 PlanRevision、Host 流量策略修订、计入方向和 UTC 周期锚点；VM 空闲时可立即转移 Owner，当前周期用量和额度一起转移，不重置。历史周期不改写，结算先等待可回放记录入账，再按周期内可核实的读数差值确认用量。平台不保存价格、货币、金额或账单。

## 宿主机控制权边界

### PVE

- Node 侧 PVE Driver 只通过固定、类型化的本地 `pvesh --noproxy` API path 操作 PVE。
- PVE 当前配置是事实来源；平台保存 inventory 投影、Binding 和必要 revision，不维护第二份完整 PVE 配置。
- 不要求、输入或存储 PVE API token，不保留 HTTP token 或 agentless fallback。
- Panel 默认通过已确认的 SSH 主机密钥安装或修复 Node；无入站 SSH 时使用签名手动包和短时出站配对。运行期由 Node 在本机调用 `pvesh --noproxy`，Panel 不连接 PVE API。
- 不直接操作 PVE 管理的 QEMU 进程、tap、磁盘、libvirt、`qm` 或 `pct`。

### Native QEMU

- Node 侧 Native Driver 只连接本机 `qemu:///system` libvirt socket。
- 平台以不可变 `NativeConfigRevision` 保存期望状态，Node 分别上报 persistent/live observed revision；接管既有实例时 Provider 保持配置权威，Panel 只开放运行操作。
- 普通硬件编辑只保存数据库目标，逐指标展示待应用差异并支持单项丢弃；管理端启动或重启停机后应用。保存不写入后端，Guest 内 reboot 不消费待应用目标。
- 显式接管配置前，Panel 把完整 Provider 配置文档和非文件事实封装为单个加密恢复包；接管后配置权威归 Panel，无法交回 Provider。
- Native 存储使用管理员验证的 `StorageLocation` 绝对根路径，不要求创建 libvirt pool；PVE storage ID 只留在 PVE Host 后端边界。
- QMP 只补 libvirt 明确无法表达的单项能力，不形成第二套 Driver。
- 不接受 raw XML、QEMU argv、hook script、任意设备或宿主机路径。

能力差异通过 Host capability 显式呈现；不支持的动作返回 `capability_missing`，不猜测命令或静默降级。

## 当前正式范围

- Host 和 Server inventory；
- PVE QEMU/LXC 与 Native QEMU 生命周期和受控配置；
- Native 受支持 Host 间的冷迁移和 hybrid migration，以及 PVE QEMU 与 Native QEMU 间的冷迁移；
- Image catalog、受控 storage、backup/restore 和 console；
- 平台用户、Owner、Plan、SelfServicePolicy、API token 和审计；
- durable Operation、重试、取消、提醒忽略和人工恢复；
- 公网流量计量、套餐额度、用量周期、超额处置和导出；
- SSH/手动 Host Enrollment、Node 安装、签名更新、备份和恢复。

## 非目标

- 订单、价格、支付、退款、税务、发票和会计；这些属于外部业务系统，不进入本平台的数据模型；
- 后端无关 snapshot，以及受支持 PVE QEMU ↔ Native QEMU 冷迁移之外的跨后端迁移；
- 多 Panel active-active、控制面 HA、跨地域自动容灾；
- 跨 Node 的分布式共享 hard quota、账户共享流量池；
- 任意远程 shell、插件脚本、raw 后端参数或通用数据隧道；
- 在 Panel 中转 image、backup 或迁移大数据。

## 信任假设

Panel 主机 root、已注册 Host root 和离线发布签名环境可信。平台用户、Guest、浏览器输入、传输网络、镜像、备份仓库和远端响应均不可信。恶意 Host root 可以伪造执行结果和计量数据，这是部署信任边界，不能靠 RPC 或账本伪装解决。

## 成功标准

- Server 在重装、迁移和后端 drift 后仍保持唯一平台身份与历史归属；
- 重复请求、断网、Panel/Node 重启不会重复危险操作；
- 宿主机后端不支持的功能明确失败，没有 token、shell、协议或数据面兜底；
- 套餐用量只来自可校准、可复算、幂等持久化的累计字节记录；
- 用户只能执行角色、Owner、policy、状态和 capability 共同允许的动作；
- 单 Panel 容量、备份恢复和故障矩阵达到 `docs/capacity.md` 的验收门槛。

## 计划维护与外部 API

平台提供计划维护公告、受影响实例提示、对应 Owner 邮件和完成记录，详见 [计划维护](maintenance.md)。Abuse 与紧急事件仍手动处理。外部业务系统通过有权 API token 直接执行现有业务动作，无需二次确认；订单、资金和外部服务号映射继续由外部系统拥有，详见 [API 自动化接入](api-automation.md)。
