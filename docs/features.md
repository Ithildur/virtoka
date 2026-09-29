# 功能范围

服务通知支持维护、一般通知与 abuse 消息。管理员可从 VM 详情或筛选多选列表发布；用户通知中心和 VM 详情提供本地已读与重新查看，重要通知可设置每次访问提醒。维护/一般通知跟随当前归属，abuse 只通知发布时的资源所有者。接口、受众与邮件契约见 [服务通知](notices.md)。

UI 只展示当前可用能力；API 对不可用能力返回 `capability_missing`。

## 控制面

- 单 active Panel 管理 Provider、Host、Server、用户、套餐、任务和用量；
- PostgreSQL 保存平台事实，TimescaleDB 管理时序数据；schema 校验与启动 reconciliation 完成前写 API 不 ready；
- 稳定 `/api/v1`、cursor pagination、幂等写请求和结构化错误；
- 管理端与用户端共享 Server、Operation、Owner 和 policy 模型。

## Host 接入与节点管理

- 默认使用两阶段 SSH Enrollment：先确认 host key，再提交一次性 root credential；没有入站 SSH、但能主动访问 Panel 的 Host 可使用非 secret 手动安装包和 5 分钟配对码接入；
- Panel 包内选择精确 OS/architecture/profile Node artifact，经签名、版本、digest 和 size 验证后安装；
- Host 支持矩阵为：PVE/AMD64 与 PVE/ARM64 稳定、Native/AMD64 稳定、Native/ARM64 实验性。Native/ARM64 必须由管理员在 Enrollment 时显式允许；PVE 的实际 Guest 能力由 Enrollment 后的 API probe 决定，不能由制品存在或远端架构自动推断；
- 每 Host 使用独立 Ed25519 控制证书、installation ID 和 controller lease；SSH 接入的 Host 另有独立 maintenance identity，手动接入的 Host 不伪造 SSH 维护能力；
- Host 控制证书由 Node 本地生成续期密钥并自动轮换；证书已过期、丢失或损坏时可由管理员使用有权 API token 或近期认证浏览器会话经 pinned root SSH 或短时出站配对显式修复 leaf，不放宽 TLS、不升级 Node、不依赖 Provider；Panel server leaf 证书也在到期窗口内自动续签；
- Node profile 固定为 `pve` 或 `native_qemu`，改变 profile 必须进入维护、移除并重新接入；
- Node 主动建立 mTLS gRPC/TCP 控制连接，并用 control、meter、console、release 四条 lane 隔离背压；
- Node health 分别显示控制通道、Daemon 本地运行、实时 Provider probe、clock、journal、release slot 和 Meter backlog。SSH host key 只属于安装/修复状态，不冒充持续健康检查。
- Node 启动只读取静态 release capability，不依赖实时 Provider/Panel 网络；动态 capability 由成功 probe 更新，断网时保留本地 Meter/journal 并标记 stale。单个 Host 离线只暂停该 Host dispatch/Meter ACK，不拖垮其他 Host 或 Panel 全局 readiness。

没有任意 shell、用户脚本、SCP fallback、远端 curl、PVE token 或 HTTP/1.1 伪降级入口。手动包只运行签名 installer，配对私钥始终由 Node 本地生成；gRPC 使用 TCP/HTTP/2，不依赖 UDP。

## Provider 与 Host Inventory

- Host 是公开计算资源；每台 Host 的一对一 Source 只作为内部控制与后端归属边界，不提供 Provider 列表或公开 CRUD；
- Host 显示资源、能力、版本、placement、维护模式、版本更新和计量健康；
- PVE topology、quorum、HA、storage/network capability 由本地 API 探测；`network.write` 还要求 Datacenter firewall 已由管理员启用，并以每 NIC 的 MAC/IP filter 和 `ipfilter-netN` 承担 VPS 防伪造基线；
- Native Host 验证 KVM、libvirt、security driver、cgroup、bridge、storage mount 和可分配资源；
- Native/ARM64 只使用探测到的 `aarch64`、versioned `virt` machine、CPU、UEFI、disk bus 和 Guest Agent 能力；镜像架构必须精确匹配，跨架构 placement/migration 不可用；
- 平台创建 Native VM 时直接生成并读回 QEMU 身份、sVirt、磁盘权限和网卡策略；任一具体要求不成立时，
  本次创建失败。接管现有 VM 时按配置项展示 `canonical/compatible/preserved_only` 管理级别；
- Node 从 checksum 保护的 `AppliedHostState` 离线恢复 topology 和单一 `EffectiveNICPolicy`，策略未精确
  读回前不启动对应 onboot VM；
- Provider remove 保留显式 drain 状态；Host 使用独立维护开关和移除前检查，存在 Binding、reservation、Operation 或未 ACK Meter outbox 时拒绝移除。

## Server 身份与 Inventory

- `ServerID` 不可复用且不随位置变化；PVE 跨 node 保留 Owner、Plan、policy、Usage、Operation 与 Audit 归属，只切换 Binding 和资源位置；
- current Binding 唯一，保留 generation/incarnation 历史；
- PVE template 进入 Media/Template inventory，不创建 Server 或 Owner；
- 外部 guest/domain 进入 `unclaimed`；外部删除及配置或位置变化形成 `missing`、`drift`；Native
  metadata 与 Binding 不一致时形成 `conflict`；
- 普通 inventory 不自动 adopt、rebind、retire，不结束 entitlement、不释放 IP/Volume，也不重写
  policy；管理员只能通过对应显式 Operation 接受或清理事实。

## 生命周期与配置

共同动作包括 create、start、shutdown、power off、reboot、reinstall 和 destroy；实际动作由 role、Owner、Plan policy、Server state、active Operation 和 Provider capability 共同决定。

- PVE QEMU/LXC：通过 Node 本地 `pvesh` 执行，保留 UPID 和 digest/pending config 语义；
- Native QEMU：通过不可变 typed `NativeConfigRevision` 和本地 libvirt 执行；
- PVE QEMU 与 Native QEMU 重装先删除旧系统盘和启动状态，再复制新系统盘，默认保留数据盘；显式选择
  格式化所有盘时，数据盘按原存储、槽位和容量重建。PVE QEMU 保持原 VMID，Native QEMU 保持原
  libvirt domain UUID，PVE LXC 不提供重装；
- 配置变更先返回 before/after change plan，标记 live、reboot-required、stop-required 和 destructive；
- 用户确认的 plan digest、current revision 和 Binding generation 固定进 Operation；
- 运行时数据盘只允许当前 PVE inventory 中的 StoragePool 或 Native StorageLocation 下 create+attach、detach、reattach、delete；PVE 与 Native Volume
  都只允许扩容，不支持缩容。PVE 按受控 backend object 从当前 config 解析实际设备并使用 resize
  UPID，不能由客户端传入 `scsiN`/`virtioN`。NIC add/edit/remove 只接受平台 Network/IPAM 派生的 bridge、VLAN、
  MAC、地址、防火墙与限速，不接受 raw Provider 配置。

`held` 是单实例的 Panel 维护冻结；`suspend`/`unsuspend` 实际暂停/恢复 QEMU Guest，成功后分别设置/清除 `server.suspended`。暂停与 held 独立，不重置业务归属或用量周期；LXC 不提供此暂停能力。
`held` 不撤销已受理 Operation 或 Node 本地授权，onboot 和救援到期收尾继续执行。

## Operation

- 状态：queued、running、cancel_requested、succeeded、failed、cancelled、uncertain；
- 同 Server 写操作串行，跨资源锁按固定全序获取；
- HTTP 幂等键和 Node journal 防止双击、超时、重连和进程重启重复执行；
- Cancel 只有 Provider 确认未执行或安全停止后才变成 cancelled；
- Retry 创建引用原任务的新 Operation，并重新授权和校验；
- 标记已处理只记录处理时间，原 Operation 仍是 failed；
- 执行或资源归属未确认时保留占用并查询；普通电源、改密已结束而结果未确认时失败收尾，允许新操作。仅资源归属等确有需要的动作提供专用、带审计的 resolve。

## 网络与 IPAM

- public/private/management/transfer 网络，支持网关、DNS、VLAN 和 IP/MAC 分配；
- VPS 使用绑定至目标宿主机的 public/private 网络；management/transfer 不进入租户交付；
- IPv4 和 IPv6 普通地址池均支持导入单个 IP、地址范围或整个网段，并可设置保留地址。IPv4 还支持整段 `/24` 分配，空闲时可切换分配方式；
- 每张网卡选择一个业务网络，可按需分配 IPv4、IPv6、双栈或不分配地址。套餐规定选中地址族的 IPv4 数量或 IPv6 前缀长度；
- Native seed 会配置同一网卡的全部 IPv4 地址；PVE 整段 IPv4 按 routed block 交付，只把主 IPv4 写入 `ipconfigN`，其余地址完成 IPAM 绑定和 anti-spoofing 放行后由 Guest 配置；
- Native routed Network 支持把 IPv6 delegated prefix 路由到同 NIC 的 IPv6 next-hop，宿主机的 IPv6 转发和上游路由由管理员配置；
- Network 可绑定 typed RFC 2136/TSIG reverse DNS Provider，用户 PTR 请求按策略自动执行或进入审批；
- 已尝试 PTR 写入的地址释放后自动撤销外部 RRset，撤销成功前，普通地址或其所属的委派子网保持隔离；
- 同 Network 的地址和 MAC 唯一；
- `counts_toward_allowance` 决定网络流量是否消耗套餐额度；
- Native bridge/tap/firewall/rate 和 PVE NIC 仅接受 allowlist typed 参数，不接受 raw 命令或 `netX` 字符串。
- Native 和 PVE 通过 ifupdown 网络草稿应用配置。Node 在重载前持久化原配置，重载前后各发起一次 mTLS 探测。
  重载或重载后探测失败时，Node 尝试本地回滚。重启时，Node 恢复尚未确认的配置事务。

## Media、Storage 与 Backup

- 支持从 `os-images.toml` 注册默认订阅，也可导入其他签名目录。各订阅单独验签、防回滚和同步，镜像按来源区分。可暂停同步或单独停用镜像，历史 Profile 和副本保留。
- 自定义 Catalog Image 先登记经 HEAD 验证的平台级 HTTP(S) source；目标 Host 首次拉取成功后封存
  checksum、size 和实际 format；
- 每个 Revision 和目标 StoragePool/StorageLocation 只有一个 ImageCopy。管理员可对多个目标分别预热或
  删除，每个目标仍是独立 Operation，不建立跨 Host 事务；
- Node 在首次使用或显式预热时从加密 source 直接下载到目标存储并校验内容；Panel 不保存或代理
  镜像字节，Host 接入不触发镜像下载；
- Volume 使用平台生成 ID；PVE Volume 绑定 inventory 自动维护的 StoragePool 和 Provider backend object，Native Volume 使用带 ownership token 的 object path 与经 Node 验证的 StorageLocation；
- PVE storage content 与 Native Volume 共享平台展示，不伪装相同底层语义；
- PVE QEMU 使用受控 storage 中的 catalog ISO volume 和固定 SATA optical slot；Native QEMU 使用
  受控 libvirt media object。两者都以 typed request、durable Operation 和只读 reconciliation
  完成 mount/eject；LXC 不伪造不存在的光驱能力；
- PVE/Native 都提供 typed backup list/create/restore；restore 覆盖原实例的当前磁盘，保留 ServerID、Binding、网络和初始化策略。仍在执行时保持占用；结束但完成未确认时报告 `restore_incomplete`，不自动重写磁盘；
- Native BackupRepository 必须与 Server pool 不同 mount identity，并记录一致性级别与校验和；
- Native 仓库可声明不可信：Panel 以 credential key 加密保存独立的 256-bit repository key，
  每次 Operation 只把它作为限时 secret 交给 Node；Node 使用随机 data key、XChaCha20-Poly1305
  envelope 和 4 MiB 分块 AEAD 写入 `.virtokabak`，manifest 发布并逐块复验后才删除明文 staging。
  restore 直接把认证后的明文流送入 libvirt volume，不在仓库或 Panel 创建明文副本；
- PVE backup 保留 PVE storage/backup 语义，不冒充 Native libvirt backup，也不接受 Native
  repository encryption 参数。跨 Provider backup/restore 明确返回 capability missing；
- retention 只在新备份确认可用后执行。

Image、backup 和冷迁移大数据不经 Panel。已开始的 Node-to-Node DataTransfer 在临时断网后从持久化 offset 自动恢复，直到成功或授权到期；不会回落到 Panel 中转。Hybrid migration 使用独立 `LiveMigrationSession` 和 libvirt/QEMU data-plane，不伪装成可断点文件传输。

## 迁移

- PVE 同集群跨 node 支持已关机 Guest 的 offline migration、运行中 QEMU 的 online migration 和运行中 LXC 的 restart migration；迁移完成后保持 ServerID、guest type 和 VMID，切换到目标 node 的 Binding；
- 同架构 Native Host 之间的冷迁移先关机再复制并校验，共享池保留地址，换址须显式确认。hybrid migration 使用独立 session 并复制全部可写盘，保留原地址，同时校验 machine ABI、CPU baseline、存储、网络/filter 和目标容量。UEFI NVRAM 与 swtpm state 由 libvirt/QEMU migration stream 传输；
- PVE QEMU 与 Native QEMU 支持同架构跨 Provider 冷迁移。源实例必须已经停止，第一版只接受使用
  NoCloud、Guest Agent 和 portable QEMU ABI 的 generalized Linux 镜像；不保存运行内存，也不支持 LXC；
- 跨 Provider 迁移默认不保留 IP。目标网络须匹配 Network kind、流量额度归属和计量属性。提交时按原 IPv4
  数量和分配方式随机预留新地址。普通 IPv6 匹配原前缀长度，没有可用地址时留空。目标 Binding 成功后才激活新租约并释放旧租约。
  只有显式勾选 `preserve_ip` 且目标地址池能合法承载原地址时才保留；NIC ID、MAC、设备槽位和计量归属不变；
- 目标只自动启动一次，失败后由人工启动和验证；无论启动结果如何，源磁盘和配置都保留到管理员或运维员显式结束迁移，浏览器保留二次确认，有权 API token 可直接调用；
- 结束迁移删除失败时继续保持迁移中；任一端运行状态不明时进入 uncertain，禁止让两端同时带同一地址上线；
- destination 是否运行不明时禁止自动重启 source，必须人工 resolve。
- 临时传输文件由后台在迁移 Operation 结束后清理；失败记录并退避重试，不阻塞 VM 操作，不把已完成迁移改为失败或 uncertain。保留源 VM 的实际磁盘删除仍属于显式结束迁移操作。

## Console 与一次性凭据

- Console 使用短期 one-time ticket 和受鉴权 typed stream/WebSocket；
- 持续校验 session、Owner/policy、Server generation、origin、并发和空闲超时；
- ticket/password 不进入 URL、localStorage、Operation、Audit 或日志；
- 平台生成的 initial credential/password reset 使用 purpose-bound `OperationSecret` 加密保存并绑定
  Owner 与 Binding generation。明文只在 Dispatcher 调用 Node 时注入内存，不进入 Operation payload、
  durable dispatch、Node journal、argv、environment 或日志。Provider 确认初始化配置已接收后擦除 input
  密文；当前 Owner 可重复查看 output，直到下一代凭据、重装、转移或销毁替代。Guest 内改密不回填。
  救援凭据仍只显示一次，结果不明时不披露也不自动重试。
- 用户可维护最多 10 个有名称的 SSH 公钥；Linux PVE QEMU/Native 创建与重装按所选 ID 固定公钥快照，
  选择公钥时不生成初始密码。PVE LXC 与 Windows 使用平台生成密码。

## 流量计量与额度

- Node 按已校准的 PVE tap/LXC veth/Native NIC 读取每张活动 NIC 的累计 ingress/egress bytes；
- boundary、counter epoch、Host boot、Binding generation 和 Node Meter SQLite outbox sequence 让重启、迁移、接口重建可对账；
- Manager 幂等拉取并 ACK 连续前缀；Host 不可达只积压，缺序列、终值丢失、clock skew 或 Meter store overflow 才标记 incomplete；
- PlanRevision 定义流量周期、流量额度和常规带宽；Host 流量策略修订只定义额度计入方向、预警阈值和超额动作；全局网络设置仅作为新 Host 的初始模板；
- Node 用本地细粒度 counter 判定并执行超额限制；Panel 只投影已限速/已解除事实，粗粒度 Usage Ledger 不驱动限速；
- 每个 Server 使用 Plan 指定的 calendar-month cycle。重装、后端重建和迁移都继续累计同一 `ServerID` 的流量；
- 周期自动结算。Node 可回放的记录先入账；错过周期边界时，同一网卡继续采集，两侧分别按实测读数结算，跳过跨界差值；
- 用户可查看用量、额度和超额。管理端在实例「统计 → 用量」展示周期列表和只读详情。

用量周期汇总和诊断证据通过 [Usage API](api.md#usageaudit-与设置) 导出。平台不保存价格、货币、金额或账单。

## 用户与授权

- User lifecycle：active、suspended、closed；关闭前须解除 current assignment 并等待用量周期结算。
- Owner 是平台资源边界，不是 PVE/API/SSH 身份；
- 用户可创建 Group、邀请成员，并把自己拥有的指定 Server 以逐 action 委派给 current Membership；Group
  不改变 Owner、套餐或用量归属，成员不能再次转授。最后 owner 被 suspend 时 Group 进入
  `owner_unavailable`，只冻结组管理写入，由平台管理员恢复 active owner；
- `SelfServicePolicy` 只存在不可变 PlanRevision；
- 后端逐项校验 principal、Owner、policy、state、Binding、revision、capability 和 lock；
- Server 只有在每张计入套餐额度的 NIC 都具备可信 MeterSource 与 baseline、`UsageReadiness=ready` 后才
  激活 Entitlement/Usage Cycle；计量失效不停止 VM，只使 Usage incomplete 并阻止新的 quota 判定；已经
  生效的限制保持到可信的 source stop 或 cycle end，再由 Node 解除；
- Host 默认、内部 QoS、安全与规范化由管理员通过 Operation 发布并强制审计；用户不需要确认，也看不到
  pending 内部参数，只看到 committed 基础资源、产品权益和 allowed actions；
- Native QEMU 与 VF 兼容接入共用 Node Agent、libvirt、存储、网络和运行操作。纯 Native 实例由 Panel
  直接持有配置权威；接管既有实例后可显式接管配置权，但不生成 VF 恢复包。VF 兼容接管不修改原有配置，只开放
  运行操作。显式接管配置前生成单个完整加密恢复包。接管成功后统一由 Native 管理，配置权无法交回 VF。
- Native 规范化只允许 Panel 配置权威的实例执行，并且只执行代码内固定 converter。Console 与稳定 NIC target 可自动发现；disk cache/I/O/discard
  必须由管理员选择，并逐 Volume 绑定当前 StorageLocation qualification。磁盘转换只在 clean shutdown
  改 libvirt driver 属性，不改变 bus、target、serial、format、QoS 或其他 Guest ABI。管理员还可为无
  snapshot/backing/bitmap 依赖的 system/data Volume 选择 `raw` 或 `qcow2`：Node 使用临时对象、完整逻辑内容
  比较和原子 attachment 切换，成功后删除源对象；中断恢复只读 old/new/mixed 状态，不重放转换。任一证据
  变化都会使整份计划失效。
- Public API token 只存 hash、明文显示一次，并受 scope、Owner/role、expiry 和 revoke 限制；
- administrator/operator 可选 TOTP MFA；未配置时每次登录必须重复确认，已配置时不可绕过。恢复码独立可选；浏览器高危动作要求近期重新认证；有权 API token 直接调用无需二次确认。

## Audit 与通知

- Audit append-only 记录 actor、角色、资源、Binding、Operation、脱敏变化和结果；
- Task 通过“待处理”标签报告失败、结果不确定与迁移残余文件，首页提供数量及筛选入口；
- outbox 与业务事实同事务，Webhook 至少一次投递、复用 event ID 并签名；
- 服务通知与邮件/Webhook 投递分别记录内容和投递状态。

## 发布、升级与恢复

- 一个自包含 Panel 包携带 Control Plane、Web、Node artifacts、manifest 和唯一 installer；
- manifest 分别记录 Panel 与 Node 版本；Panel 成功后向全部已接入 Host 后台下发包内 Node artifact；
- release 使用离线 Ed25519 key 签名、严格递增的 SemVer 版本、精确 target 和 artifact digest；
- 固定的本机更新执行器验签并完成 Panel/schema 切换；Node 更新不参与 Panel 提交；
- durable update journal 是 Panel 恢复的事实来源；
- 更新不创建专用数据库快照；管理员通过独立备份流程维护 PostgreSQL custom-format dump、匹配
  release/schema、完整 credential keyring、配置和 trust state，并在离开 root-only staging 前使用外部
  recipient/KMS 加密；
- Panel 与 Node release 各自只保留 current/previous 两个程序版本；单个 Node 最多尝试更新三次，失败后保留 Node 更新记录；
- restore 后显式 takeover controller lease 并轮换 per-Host identity。

## 明确不支持

- 旧 Remote/GuestRef API、PVE HTTP token、env/file token ref；
- 任意 Provider 参数、raw XML/QMP、shell、脚本和通用文件传输；
- Panel 大数据中转或直达失败后的代理兜底；
- 自动 adopt、危险任务自动重试、结果不明时自动回滚；
- 多 Panel active-active、无限规模、跨 Provider 在线迁移和分布式硬流量配额。

## 计划维护

管理端提供草稿、影响预览、发布、进展更新、开始、完成和取消。Host/指定 VM 范围依据稳定 ServerID、当前 placement 和 Owner；用户与管理端 VM 列表、详情显示活动维护及超时状态，按用户合并发送中英文必发邮件。公告独立于 Host maintenance 和电源操作，历史及实际投递结果可查。详见 [计划维护](maintenance.md)。
