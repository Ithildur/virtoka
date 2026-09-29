# 故障恢复矩阵

本矩阵定义“发生故障后系统可以声称什么”。恢复优先读取 durable fact，不以连接错误、缓存、文件存在或超时猜测结果。详细转移见 `docs/state-machines.md`。

## 事实优先级

1. Provider 当前对象、精确后端引用、配置读回和 task terminal result；Native 同时读取 metadata/incarnation；
2. Node Operation journal、typed lock、Meter SQLite/outbox 和 update slot journal；
3. Panel Operation/Binding/reservation/Usage/update journal；
4. inventory/metrics/UI cache 只用于定位，不能决定危险终态。

同级事实冲突时进入 conflict/uncertain，禁止“最后更新时间较新者胜出”。

## 通用故障

| 故障 | 保持的事实 | 自动恢复 | 禁止动作 | 人工入口 |
| --- | --- | --- | --- | --- |
| Browser 关闭/请求超时 | Idempotency key、Operation | 重新读取原 Operation | 用新 key 重复危险动作 | Task 详情 |
| Manager 进程退出 | PostgreSQL queued/running/uncertain、lock、outbox、ACK watermark | 启动 reconciliation 后再 ready | 启动即重放 running、清锁 | System recovery/Task |
| gRPC lane/控制网络断开 | Node journal 与 provider ref；unary Operation 不绑定 lane | Daemon 继续；各 lane 独立退避重连后以相同 OperationID 查询，stream 重新建立 | 取消已接收写入、把断开写成 failed/cancelled | Task resolve |
| Panel 控制监听退出 | Daemon 继续任务、reconciliation 和 Meter SQLite | Panel 恢复后 Node 主动重连 | 重建 Operation、停止本地计量 | Host health |
| Daemon 退出 | journal/Meter SQLite/DataTransfer offset/Provider 当前状态 | 普通启动不等待 Provider；按 task/backend readback 对账；Native destroy 可续做固定磁盘清理 | 重放无 task ref 的未知电源动作、扩大删除集合 | Host recovery |
| Host 断电 | Provider/Node 本地状态不可达；Panel observed stale | Host 恢复后按 installation/boot epoch 对账 | 清 Binding、结束 Usage、自动重放 | Host + Usage health |
| Host 重启且 Panel 离线 | 宿主机网络配置和 checksum 有效的 `AppliedHostState` | 宿主机加载持久网络配置，Node 在 onboot 前恢复并读回 fail-closed base rule 和 NIC policy | 等 Panel 在线才恢复；先启动无过滤 VM | Host recovery |
| `AppliedHostState` 损坏或读回失败 | 最后 committed revision 无法证明已应用 | Node 启动失败且相关 onboot VM 保持停止 | 用空策略继续 READY、从 Panel 缓存猜状态 | Host recovery |
| 单个 Host controller lease 丢失 | Node 已接管任务继续、Meter 本地采集继续；其他 Host 不受影响 | 仅暂停该 Host 的远端 dispatch/ACK，实际续租成功后恢复 | 向该 Host dispatch 新写或 ACK usage；把故障扩大为全局 maintenance | Host takeover |
| lease monitor/PostgreSQL 全局故障 | 平台事实与各 Node 本地状态保持 | 全局只读，修复 monitor/数据库后重新完成一轮检查 | 绕过 guard dispatch 或 ACK | System recovery |
| PostgreSQL 不可写、连接耗尽或存储耗尽 | 未提交事务不对外确认 | backpressure/health failure；Timescale job lag 在数据库状态中展示 | 业务事实未提交却返回 accepted | System database |
| Native Host 具体能力变化 | probe evidence + 当前配置 | 不再调度依赖缺失能力的新操作；既有 VM 继续运行并展示具体差异 | 自动停机或用单一等级掩盖缺失能力 | Host capability/Normalization |
| 最后可用 Group owner 被 suspend | User session/token 撤销 + Group `owner_unavailable` 同事务 | 冻结组管理写入；管理员恢复 active owner 后解冻 | 拒绝 suspend、批量改写历史委派 | Group recovery |

## Create

| 故障点 | 持久事实 | 恢复判定 | 合法结果 | 人工动作 |
| --- | --- | --- | --- | --- |
| Server 事务前退出 | 无事实 | 同幂等键重新提交 | 新请求 | 无 |
| reservation 后 Manager 退出 | queued Operation + reservation | reconciliation dispatch | 继续原 Operation | 无 |
| Node intent 前断网 | queued/dispatch count | 查询 Node 无 journal 后可继续 | queued/running | 无 |
| Node journal 后、task ref 前断电 | journal `dispatch_interrupted/provider_acceptance_unknown` | 查询 task、精确 backend readback、Native metadata；普通动作确认执行结束但结果未知时失败释放，资源归属未明则保留锁 | succeeded/failed/uncertain | 仅专用归属恢复入口；禁止重放 |
| Provider 请求后响应丢失 | journal intent，无 terminal | 查询 task/backend ref/config；普通动作先确认 worker、锁和 pending 均已结束 | succeeded/failed/uncertain | 新操作或对应专用恢复入口 |
| backend 已建、Binding 未写 | 预留的 backend ref 可精确读回 | verify Operation/Server/generation 后 bind；Native 同时验证 metadata | active | 冲突时 adopt/cleanup |
| backend ref 被外部占用 | reservation 与当前 Provider 冲突 | 不换号自动重建 | failed/conflict | 处理外部对象后 retry 新 Operation |
| Native metadata 重复/缺失 | Native backend 身份不可信 | 不建立 Binding | unclaimed/conflict | 显式 adopt/rebind/retire |

## Reinstall

| 故障点 | 恢复判定 | 合法状态 | 禁止动作 | 人工入口 |
| --- | --- | --- | --- | --- |
| PVE 停机响应丢失 | 读取当前 power state | 仍运行时重试幂等 power-off；已停止时继续 | 未确认停机即替换系统盘 | Task |
| PVE 旧盘删除中断 | 对比预写 journal 中的 system/data/EFI object、当前 config 与 storage content | 只补删仍精确匹配的旧对象；全部缺失后继续 | 按 storage/name 扩大删除范围 | Resolve |
| PVE 系统盘导入响应丢失 | 确认旧对象已删除，再读取 task 与当前 system/data/EFI identity | 新盘已出现则继续 finalize；没有可证明结果则 uncertain | 重放系统盘导入 | Resolve |
| PVE finalize 中断 | 读取新系统盘、EFI、数据盘与 cloud-init | 从可证明的步骤继续，数据盘按请求保留或重建 | 恢复已删除的旧盘 | Resolve |
| Native 删除或创建响应丢失 | 精确 domain UUID、metadata 与受管 Volume object | absent 可重试；已创建则读回；其余 uncertain | 猜测对象或扩大清理范围 | Resolve |
| Provider 已完成、Binding 未切 | 目标 backend ref、配置和 Volume 身份可验证 | 原子切下一 generation | 换号或创建第二份实例 | Resolve conflict |
| Meter old boundary 丢失 | counter 终值无法证明 | 周期汇总已取得的差值 | 用 RRD/零填补 | Host 计量诊断 |

## Destroy

| 故障点 | 恢复判定 | 合法状态 | 禁止动作 | 人工入口 |
| --- | --- | --- | --- | --- |
| destroying 事务后未 dispatch | queued + locks/ownership 保留 | 继续原 Operation | 释放 Binding/IP/Volume | Task |
| Provider delete 响应丢失 | 查 task + incarnation | succeeded/failed/uncertain | 超时即 deleted | Resolve |
| backend 已删、Meter terminal 缺失 | backend absent，保留最后可用读数 | 资源按销毁流程处理，周期自动结算 | 推算 terminal 读数 | Host 计量诊断 |
| Native domain 已删、Volume cleanup 失败 | 原 durable intent 的固定磁盘集合、存储身份、当前所有 domain 附件 | 原 Operation 续删未被使用的磁盘，失败继续 uncertain | 扩大路径删除、删除已被其他 domain 使用的磁盘 | Task 诊断 |
| PVE 配置已删且 task ref 丢失 | 缺失配置与可枚举的磁盘不是完整删除回执 | 保持 uncertain 和平台资源 | 用枚举为空推断所有存储已清理 | 管理员核验原任务及存储 |
| 外部已删除 | missing finding | Owner/Usage/Binding 保留 | 自动当作平台 destroy | 显式 retire/resolve |
| Panel 在 tombstone transaction 后退出 | transaction 已原子提交 | deleted | 重新删除 Provider 对象 | 无，刷新投影 |

## Native 冷迁移

| 故障 | 判定 | 合法状态 | 禁止动作 | 人工入口 |
| --- | --- | --- | --- | --- |
| destination reservation 后退出 | reservation + transfer offset | resume 同 DataTransfer | 新建第二套 destination | Task |
| source 停止前失败 | source 仍 running/current | failed，释放未使用 reservation | 继续 copy/start | Retry |
| source 已停、copy 中断 | source stopped + destination staged | resume chunk/offset | 自动重启 source同时保留 destination | Task |
| destination 已校验成功、最终 ACK 丢失 | destination durable success + source full offset | Manager 收敛 source success 后继续 | 重新复制或等待 source 猜测成功 | Task |
| copy 完成、destination define 前退出 | digest verified staged volumes | 继续原 Operation | 重新复制为新对象 | Task |
| destination start 响应丢失 | 只读观察目标 domain/incarnation | 按实际 running/stopped 继续，不重放 start | 自动启动 source 或再次 start | Task |
| destination ready、Binding 未切 | target marker + power + Volume digest | 切 generation 后保留 source | 先删除 source | Resolve |
| Binding 已切、人工删除 source 失败 | destination current + retention | 保持迁移中并再次人工确认 | 自动重试删除 | Server detail |
| 跨 Provider 迁移已结束、临时文件清理失败 | 固定 spool 身份、独立清理回执与错误码 | 迁移结果及 VM 占用不变；已有后台 worker 退避重试，重启后继续；原 Task 标记待处理、成功后移除清理问题标签 | 将迁移改回 uncertain、要求人工保留目标、删除 VM 磁盘或重新激活 | Task 执行步骤、可订阅的失败/恢复 Webhook、清理记录及日志 |

## Backup

| 故障 | 判定 | 合法状态 | 人工入口 |
| --- | --- | --- | --- |
| repository 不可达 | 无 staged object 或 partial manifest | failed，可安全 retry 新 Operation | Backup detail |
| stream 中断 | DataTransfer chunk/offset/digest | resume 同 transfer | 任意 offset 拼接 | Task |
| object 写完、manifest 未提交 | staged object + digest | verify 后 available 或清理 owned staged object | Repository recovery |
| digest/size 不符 | object 不可信 | failed/quarantined | 标 available | Repository recovery |
| Panel 退出后 Node 仍上传 | Node journal + transfer ID | 重连查询/继续 | 创建第二 backup | Task |
| Backup create/verify 投递凭据过期 | 原 dispatch 已被同一 installation 接收且任务非终态、固定的 repository revision | 从原 revision 重新取得凭据继续原任务；首次投递仍受原 TTL 限制，终态不再提供凭据 | Backup detail |
| Guest Agent 缺失或 freeze 失败 | PlanRevision consistency policy + attempt phase | `fail` 直接失败；仅 `allow_crash_consistent` 可明确继续 | 静默降级并标 guest-frozen | Backup detail |
| backup 后 thaw 失败 | 已验证对象 + thaw attempt | 保留真实对象状态并记录解冻恢复事件，重连后先确认 thaw | 隐藏故障事实或重复 freeze | Host/Backup health |
| retention 与 restore 并发 | refcount/lock | retention 等待/跳过 | 删除正在 restore/baseline 对象 | Backup lock view |

## Restore

| 故障 | 判定 | 合法状态 | 人工入口 |
| --- | --- | --- | --- |
| 写盘前源校验失败 | digest/manifest，尚未执行 overwrite | failed，当前磁盘不变 | 修复备份或选择其他备份 |
| 覆盖磁盘中断 | 固定的当前目标/磁盘集合、Node journal、PVE UPID、完成回执 | 仍可能执行则 uncertain；确认结束且无完成回执则 failed/restore_incomplete，磁盘可能部分覆盖 | 明确提交新 restore；不自动重放或删除当前磁盘 |
| 当前配置恢复失败 | 当前网络/防火墙/初始化意图与读回结果 | 不启动 Guest；执行结束后报告未完成，不能标成功 | 排查配置后重新恢复 |
| 可选启动结果不明 | `restore_start_dispatching`/task ref 与实际 power | 只读查询，不再次提交 start；运行达到预期后完成 | 查看任务和当前电源 |
| 完成回执后 Panel 退出 | 同一 Binding、当前磁盘读回与 PostgreSQL 事务 | 对账更新原资源的观察事实，不创建新 Server 或 Volume 集合 | Task |

## Meter / Usage

Panel 尾部审计只比较保留记录，不写入用量、不改变 ACK。其他任务正常推进 ACK 不代表账本差异；
数据库、RPC 和证据不可用错误保留原语义，失败后至少间隔一分钟且不早于下一采集周期重试。
同一 installation 的重复 checksum 差异保留一个未关闭的 `node_panel_ledger_mismatch` 事件。
管理员核对证据后，可通过 Host Meter integrity event 的 resolve API 填写原因并结束该事件；
该决定保留历史计量异常和 Node 的数据丢失事件。

Node 的 ACK 超前且无法回放缺失前缀时，同一 installation 只记录一个未关闭的
`node_ack_ahead_of_ledger` 事件。后续轮询和实例操作遇到同一缺口时不重复通知。

| 故障 | 判定 | 合法状态 | 禁止动作 | 人工入口 |
| --- | --- | --- | --- | --- |
| Node 在 Meter transaction commit 前断电 | SQLite 回滚整个 batch | 重启后从最后 checkpoint 继续，不产生 sequence | 修复半条记录或跳号 | 无 |
| commit 后 ACK 前断网 | record 仍在本地 outbox | 重发，中央 ACK watermark 与顺序校验在同一事务去重 | 按重传次数累计 | 无 |
| 中央 commit 后 ACK 丢失 | Ledger 已有 sequence | 重发并 ACK contiguous prefix | duplicate line item | 无 |
| Panel 从旧备份恢复 | Node 已 ACK 记录归档 + source 事实 | 从中央 watermark 后按原 sequence 重放；超出本地保留窗则明确标 incomplete | 把 Node watermark 当作数据丢失或补零 | Usage health |
| Panel/控制网络暂时不可达 | Node SQLite checkpoint + outbox | 继续本地采集，只增加 backlog/Host health | 标 usage incomplete 或补零 | Host health |
| 激活前找不到可信计量点 | `UsageReadiness=blocked` + reason/Meter mapping | 保留管理员只读事实；校准并建立新 baseline 后显式切 ready | 激活 Entitlement/Usage Cycle 或用指标估算 | Server usage readiness |
| 已激活 Server 丢失计量点 | existing cycle + last valid counter | VM 继续，已验证前缀计入可信下限，未知尾段标记 incomplete；停止新 quota 判定，保留已生效限制直到 source/cycle 结束 | 停 VM、补零、Panel 主动解除限制或退出 Node | Usage health |
| 关机缓慢、失败或结果不明 | Node 活动 source 与累计 counter | VM 仍运行期间继续采样；接口消失且终值不可读时保存 incomplete | 在预检阶段写完整 `server_stop`，将仍运行的区间当作停机 | Task + Usage health |
| NIC 删除未执行或被 Provider 拒绝 | 原 source 与真实接口 | 继续采样，接口实际消失后才结束 epoch；缺失终值则 incomplete | 因删除意图提前停采 | Task + Usage health |
| 单个 VM 的 Meter mapping 失败 | 各 Server 独立的映射与 source | 保留该 VM 错误并继续同步同 Host 其它 VM | 单个对象故障终止整台 Host 的同步 | Usage health |
| Hybrid 迁移时源 tap 提前消失 | 源 Node quota accumulator + 持久化 destination carry + incomplete terminal | 目标 Node 从 carry 继续额度判断，周期按可核实用量结算 | 用 Panel 粗粒度投影覆盖 carry、清零额度或静默补齐 | Migration + Usage health |
| interface/counter reset | 新 epoch + boundary | 分段计算，终值缺失时保留 incomplete | 负差当回绕通吃 | Usage health |
| cycle boundary missed | timestamp/clock/sequence 证据 | 后续读数证明边界缺失后，按周期内可核实的区间结算 | 跨界 delta 全塞一侧 | Usage health |
| Host clock skew | monotonic/UTC 不可信 | 阻止 finalize/provision/update，Meter outbox 保留 | 修改历史时间戳 | Host clock + Usage |
| Meter SQLite 达硬上限 | 未 ACK prefix 不可覆盖 | capacity exhausted + incomplete | 删除最旧记录伪装健康 | 恢复链路/容量处理 |
| Meter outbox 排空后的完整性恢复 | ACK watermark、sticky failure、活动 source | 关闭旧 epoch 为 incomplete，持久化恢复标记并建立新 epoch；历史损失按时间封口 | 清除事件后继续复用旧 epoch | Usage health |
| Meter SQLite 损坏或 sequence 不连续 | quick_check/metadata/record 证据 | 停止推进 ACK，保留完整性故障与已入账证据 | 重建或跳过损坏记录 | Usage health |
| metrics downsample 失败 | MetricSample only | 图表受影响 | 触碰 Usage Ledger | Metrics health |
| finalized 后迟到 record | immutable finalized cycle | 按计量入账规则处理记录，周期结算结果固定 | 重写 finalized total | Usage evidence |

## Release Update

| 故障点 | 事实源 | 合法状态 | 恢复 |
| --- | --- | --- | --- |
| 新包验签前 | 当前 Panel binary/release trust | 未开始 | 拒绝执行新代码 |
| 请求入队后 executor 未启动 | request.json + status.json | queued | systemd path unit 重启同一请求 |
| transaction prepared 后退出 | root transaction + signed bundle identity | prepared | root executor 继续同一事务 |
| maintenance 后 Panel 退出 | transaction + old Panel release | maintenance | 旧 Panel 只读启动，executor 继续 |
| Panel slot 切换前退出 | root transaction + signed bundle identity | maintenance | 继续或回 previous release |
| schema migration 命令失败 | PostgreSQL transaction + root journal | update_incomplete | 保留候选包和事务，排除原因后显式恢复 |
| schema migration 提交成功或结果不明 | candidate migration + root journal | update_incomplete | 只允许候选版本幂等重跑并向前完成 |
| Node 传输、探测或重连失败 | update_hosts + Node local journal | queued/failed | 后台最多尝试三次；最终失败保留 Node 更新记录 |
| Panel committed 后发现缺陷 | 已提交版本 | committed | 发布更高的 SemVer 版本；不自动降级 |

## Enrollment / Identity

| 故障 | 合法状态 | 恢复 |
| --- | --- | --- |
| host key 未确认 | probe only | 管理员带外核对 |
| bootstrap credential 请求中 Manager 退出 | failed，无 credential 持久化 | 重新输入 |
| artifact 上传中断 | pending/failed staging | 同 fingerprint 重新开始并清理 owned staging |
| installer 已运行、mTLS hello 未验证 | pending control identity | Node 继续主动重连；Manager 按已记录证书指纹验证 installation ID 后事务确认，不能直接标 enrolled |
| 控制证书已装、Manager 未记录 active | enrollment pending | 保留 pending 指纹并继续验证；不得签发另一身份后猜测 Node 当前使用哪一张 |
| Host 续期 CSR 已生成、Panel 未签发 | Node durable pending key | 重试同一 prepare，返回同一 key 的 CSR |
| pending 证书已落库、Node 未确认安装 | active + pending | 通过 active lane重发同一公开证书；不生成第三张身份 |
| Node 已原子安装、响应/进程丢失 | pending 指纹回连 | pending 可认证 exact installation；观察 control lane 后事务切 active |
| Panel 已切 active、旧 lane 尚存 | new active + old session | 主动断开 Host 全部 lane，由新 active 指纹重连 |
| Host leaf 已过期、丢失或损坏 | old active + 可替换 pending | 近期管理员经 pinned root SSH 执行窄 repair；保持 installation/release/profile、journal/Meter 和同一 CA，exact pending 指纹回连后才切 active |
| SSH repair 已安装 leaf、Panel 响应/进程丢失 | old active + repair pending | pending 指纹可直接回连；事务幂等切换，或重新输入一次性 credential 替换不可达 pending；不恢复 root credential |
| Panel server leaf 进入到期窗口 | 原子续签公开证书 | handshake 动态读取新证书；24 小时连接年龄强制逐步重连 |
| host key 突变 | host_key_change_pending | 阻断所有操作，带外确认后 re-enroll |
| identity rotation 中断 | old/new 并存、rotation_pending | 新 key 验证后继续或用 old 回退 |
| old Panel 与 restored Panel 争 lease | maintenance/read-only | 确认旧 Panel 停止，轮换 identity并取得 lease |

## Panel Backup / Restore

| 故障 | 合法状态 | 恢复 |
| --- | --- | --- |
| backup 中途失败 | private staging，无发布 archive | 清理本次 staging，旧 backup 不变 |
| archive 缺 keyring/release/schema | invalid backup | 拒绝恢复 |
| checksum/manifest 不符 | invalid/quarantined | 拒绝恢复 |
| restore staging 检查失败 | 原运行目录不变 | 修复介质/选择其它 backup |
| 数据库已切换、文件切换或清理失败 | archive-bound journal，Panel 拒绝启动 | 同一 archive 续做切换和清理；禁止仅回滚数据库或换备份接管 |
| control server leaf 过期 | CA、签名和私钥一致 | staging 内续签 leaf，保留原 CA；身份不匹配则拒绝 |
| 原子替换后启动失败 | maintenance | 使用匹配 backup 恢复，不能拼接版本 |
| reconciliation 未完成 | not ready | 查询 Node/Provider，不 dispatch |
| 任一必需 Host takeover 不完成 | maintenance/read-only | 恢复 Host 通道或显式接受 orphan 后处理 |

## 人工恢复最低证据

任何 Resolve 页面至少展示：Operation ID/input digest、ServerID/current generation/incarnation、Provider task ref、Node journal phase、Provider 当前对象、相关 reservation/lock、Meter boundary/Usage 影响和最后 Audit。管理员选择动作后再次读取 revision；变化则返回 conflict，不能用陈旧证据强制提交。

不存在通用“清锁”“标成功”“忽略冲突”按钮。每种恢复动作都是有约束的领域 Operation。
