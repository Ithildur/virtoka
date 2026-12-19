# 威胁模型

## 范围

本模型覆盖 Panel、Browser/Public API、Node 主动 mTLS gRPC 控制通道、SSH 与手动配对安装/修复入口、Node Daemon、PVE/libvirt Driver、Meter/Usage、release/update、backup/restore 和直达数据面。它不把恶意 Host root、宿主机固件或虚拟化内核攻破伪装成平台可解决的问题。

## 资产

- Server identity、Owner、Plan、policy、Binding 和 lifecycle；
- Operation intent、锁、provider result 和人工 resolve；
- Usage 原始 counter、cycle、adjustment 和 finalized line item；
- Web session、MFA、Public API token；
- credential keyring、控制 CA/证书、Host SSH maintenance private key、host key、controller lease；
- release trust key、已提交的版本号和清单摘要 和 update journal；
- console ticket、initial password/cloud-init 等一次性 secret；
- Image/backup/Volume 内容与 DataTransfer credential；
- Audit、notification outbox 和 backup archive。

## 信任域

| 主体 | 信任级别 | 能做什么 | 不能由系统保证什么 |
| --- | --- | --- | --- |
| Panel 主机 root | 完全可信 | 读取控制面进程、PostgreSQL credential、keyring | root 被攻破后的机密性/完整性 |
| PostgreSQL 管理员 | 对控制面持久化完全可信 | 读取或修改平台事实与 Timescale 数据 | 数据库管理员恶意修改后的机密性/完整性 |
| 已注册 Host root | 对该 Host 执行与计量可信 | 控制 VM、伪造本机结果/counter | 检测恶意 root 伪造流量或 Provider 状态 |
| 独立签名环境 | 信任默认分支的签名工作流 | 签署发布清单 | 发布私钥失陷后的自动网络内恢复 |
| 平台 administrator/operator | 受角色约束的可信操作者 | 执行授权管理动作 | 绕过强制审计、作用域及浏览器近期认证 |
| support/viewer/user | 不可信输入主体 | 执行 policy 允许动作 | 访问其它 Owner、Host/Provider secret |
| Browser/网络 | 不可信 | 传输请求、响应和 WebSocket | 防止已受控终端读取当前用户可见内容 |
| Guest | 不可信 | 产生网络/资源负载 | Guest 内自报 counter 或身份作为用量事实 |
| Image/backup repository | 内容与可用性不可信 | 保存/提供对象 | 未加密时的机密性、恶意删除或回滚 |
| PVE/libvirt/QMP response | 不可信边界输入 | 描述后端状态 | 任意形状/文本都能直接进入 UI/日志 |

## 攻击面与控制

### Web/API

威胁：credential stuffing、session theft/fixation、CSRF、跨 Owner 越权、ID enumeration、重复危险请求、SSRF、过大 payload 和错误泄密。

控制：

- opaque session hash、HttpOnly/Secure/SameSite 浏览器会话 Cookie、固定两小时票据和每 15 分钟显式续签；
- 续签原子替换票据与 CSRF，旧版本只在短并发宽限内共同有效；普通 API 请求不延长票据；
- cookie-auth 写请求校验 Origin/CSRF；登录/MFA/recovery/token endpoint 分别限速；
- administrator/operator 可选 TOTP；未配置时每次登录要求重复确认，已配置时始终校验第二因素；浏览器高危动作要求近期重新认证；有权 API token 直接调用不要求二次确认，角色、scope、Owner 和领域约束仍生效；
- 后端按 principal + typed action + Owner/policy/state/Binding/capability/lock 授权；
- opaque platform ID、稳定 error code、有界 details；
- 写请求 idempotency key；
- body/depth/string/list/page/stream 上限；
- catalog/webhook URL 在每次 redirect 后重验 DNS/IP，拒绝 loopback、link-local、metadata 和管理网段；
- CSP、frame denial、MIME sniffing 禁止、最小 Permissions-Policy、HTTPS HSTS。

### Host Enrollment、maintenance 与 Node gRPC

威胁：安装 MITM、无提示 host key 替换、bootstrap credential 或配对码落盘、短码爆破、手动包被替换、命令注入、PTY/forwarding、通用 shell/file transfer、控制证书冒用、双 Panel 控制同一 Host、超大 frame 或慢 hello 耗尽资源。

控制：

- 两阶段 host-key probe + 带外人工确认；
- bootstrap credential 只存在当前进程内存，失败后重新输入；
- 固定 staging、artifact、installer、path 和参数；
- 手动安装包不含 code、控制私钥或 maintenance key；package 由已认证 Panel HTTPS 下载并经可信渠道传到 Host，installer 在执行前校验固定 release signature、版本、digest、size、OS、architecture、profile、HostID、Panel origin 和 control CA，并拒绝覆盖 SSH-managed Node；
- 配对窗口固定 5 分钟且整个 Panel 同时只有一个；code 由 CSPRNG 无偏生成，只保存 domain-separated hash，只显示一次并经 stdin 输入，不进入 argv、environment、archive、Audit 或日志；
- 无窗口、错 code、过期、not-ready 和限速统一为 404；Node 配对客户端只接受 exact HTTPS origin、TLS 1.3、系统 trust store，且拒绝 redirect；
- SSH 每 Host Ed25519 key，forced command 只允许固定 restart，拒绝 PTY/X11/agent/port forwarding；
- Node 每 Host Ed25519 客户端证书；TLS 1.3 同时验证私有 CA、HostID URI、installation ID、指纹、有效期和 Host lifecycle；
- 手动接入和出站修复只传 Node 本地签署的 CSR；Panel 在 exact 新指纹建立 control lane 前不激活身份，取消或超时会吊销未完成证书；
- Host 续期私钥由 Node 本地生成，Panel 只保存 CSR 对应公开证书；active/pending 切换必须观察 exact 新指纹回连并原子 Audit，响应丢失复用同一 pending 状态；
- Node 只主动访问配置的 Panel TCP endpoint，一个 HTTP/2 connection 使用 control/meter/console/release 四条 lane；hello 有 deadline，lane 与逻辑 channel 都有并发和消息上限；
- typed allowlist RPC，无 exec/shell/raw argv/path/environment；
- frame/stream size、deadline、并发和 backpressure；
- installation ID、profile、release、controller lease 绑定每个 privileged request；
- Node 本地 journal/lock 防止另一份 Panel 数据库绕过互斥。

SSH 是默认安装和固定修复入口；手动包与短时配对只为无入站 SSH 的 Host 提供显式备用入口。业务控制只经过 mTLS gRPC。原生 gRPC 使用 TCP/HTTP/2，不依赖 UDP，也不可能在保持双向 stream 语义的同时静默降为 HTTP/1.1。

### Provider Driver

威胁：用户输入进入 argv/XML/QMP/path，secret 出现在 `/proc`/日志，异常 response 导致错误动作，PVE placement/VMID 复用夺取其它资源，Native libvirt confinement 被绕过。

控制：

- PVE 固定 `pvesh --noproxy` path/argv/JSON DTO；protected secret 使用窄 stdin/fd adapter；
- Native typed libvirt API 和 allowlist XML renderer；QMP 每能力一个 adapter；
- 数据库 current Binding 与 backend ref 唯一性；Native 额外验证 generation/incarnation metadata；
- dispatch 前实时 revision/placement/capability 校验；
- PVE 不直接操作 QEMU/libvirt，Native 不开放 raw XML/args/device/path；
- 检测 root QEMU、无 sVirt/AppArmor/SELinux/seccomp/cgroup 时拒绝 Native Host。

### Operation 与故障恢复

威胁：HTTP/控制通道重试重复创建/删除，late result 覆盖终态，锁随进程退出丢失，部分成功后过度回滚扩大损失，cancel 被伪装成功。

控制：

- Manager durable Operation/idempotency/typed lock；
- Node 在 Provider 前 durable intent，Operation ID + input digest 幂等；
- terminal conditional update；
- cancel_requested 等待 Provider 事实；
- 执行或资源归属未确认时保留必要锁；执行已结束的普通动作不因结果无法读回而无限占用实例。资源归属等专用 resolve 带 evidence/reason/Audit；
- 只清理当前 Operation 已持久化预留且后端引用仍精确匹配的临时资源；Native 额外验证 ownership metadata。

### Secret

威胁：一个根密钥跨域复用、nonce/associated data 错误、明文进入普通 payload、结果不明自动重投 password、备份缺 key 或泄漏 key。

控制：

- OS CSPRNG 独立 256-bit credential key，XChaCha20-Poly1305、随机 nonce、key/cipher version 和 domain-separated associated data；
- session/API/recovery token 只存独立 domain-separated hash，不从 credential/TLS/SSH/release key 派生；
- OperationSecret 有 direction/purpose/OperationID/expiry/state；
- console ticket/password 显示/领取一次，不进 URL/localStorage/log；
- keyring 与数据库配对备份，archive 用外部 recipient/KMS 加密；缺 key 明确失败。

### Meter 与 Usage

威胁：重复/缺失 record、counter reset、cycle boundary 归错、outbox 覆盖未 ACK 数据、用 RRD/估算补量、Host root 欺诈。

控制：

- 校准的 Host NIC 累计 `uint64` counter、MeterSource/epoch/sequence/boundary；
- Node SQLite append-only 传输队列，中央提交后只 ACK 连续前缀；原记录块与对应 source 事实在 ACK 后按保留策略回收，Panel/控制网络断线只形成 backlog；
- Usage Ledger 唯一约束、原始行不可更新、adjustment 引用原事实；
- Plan 周期/额度与 Host 方向/预警/超额动作分别固化到 Usage Cycle；
- gap/clock/reset/overflow 标记 incomplete，未触发的 quota 保持 fail-open ；已生效限制不因证据故障自动解除；
- metrics/Usage 分库表和 retention；
- 明确声明 Host root 能伪造本机计量，平台无法检测。

### Console 与 Stream

威胁：ticket 重放/URL 泄漏、跨 Owner 连接、Server reassignment 后会话继续、无界带宽和 stream 饥饿 control RPC。

控制：

- one-time ticket 绑定 principal/ServerID/generation/expiry；
- ticket 通过 protected body/header 传递，不进入 URL；
- WebSocket 校验 Origin、session、Owner/policy，并持续响应 reassignment/hold/suspend；
- per-user/server 并发、idle timeout、最大流量和 backpressure；
- unary control 与 method-scoped stream 分配独立上限。

### Release 与 Update

威胁：未信任包自签、制品 mix-and-match、rollback、签名私钥进入产物、candidate 部分成功后混合版本运行、更新断电猜阶段。

控制：

- 独立发布 trust anchor 先验签根包；
- Ed25519 签名、确定性清单、SemVer 防回滚、target/profile/size/digest/protocol；
- 签名和打包共用一个与构建、发布隔离的 Runner，不检出仓库、不运行构建产物。只有 OpenSSL 签名步骤使用私钥，步骤结束后才下载构建文件。签名绑定清单内容，构建源码及依赖仍需审核。
- runtime 只保存 public key 与 已提交的版本号和清单摘要；
- root-owned durable update journal；
- Node current/previous slot、candidate 只读 health；
- Panel/Node component version 分开记录；Panel readiness 成功后才异步向已接入 Host 下发匹配 Node artifact；
- Node 更新任务最多重试三次，最终失败保留更新记录且不改变 Panel commit；
- key 失陷通过 out-of-band re-anchor，不提供网络自动信任替换。

### Backup、Restore 与 Takeover

威胁：不一致备份、数据库与 keyring/release 不匹配、备份被回滚/篡改、恢复后重复 dispatch/ACK、旧/新 Panel 同时控制 Host。

控制：

- `pg_dump -Fc` 一致性快照 + manifest/checksum + PostgreSQL/TimescaleDB/release/schema/keyring/trust state；
- 外部 recipient/KMS 加密；
- 停服务、staging restore、完整性检查和原子替换；
- restored epoch reconciliation；
- 确认旧 Panel 停止，获取每 Host controller lease 并轮换 identity；
- takeover 未完成保持 maintenance。

### DataTransfer 与内容

威胁：Panel 成为大数据瓶颈、任意 URL/path listener、repository credential 泄漏、中间人、对象截断/替换。

控制：

- purpose-bound manifest；source/destination/Operation/object/size/digest/expiry 绑定；
- Node-to-Node TLS 1.3 mutual pinning，临时 key fingerprint 经已认证 gRPC 控制面交换；
- chunk sequence、offset、digest、deadline、backpressure；
- terminal 关闭 listener 并销毁临时 private key；
- 直达失败返回 capability_missing，不启用通用 Panel proxy。

## 残余风险

- Panel root 可读取控制面 secret 并修改平台事实；
- Host root 可控制本机 VM、伪造 Provider 结果、流量 counter 或 Meter SQLite；
- 单 Panel 停机期间控制操作不可用，且没有自动 HA；
- 外部 repository 可删除/回滚对象；checksum/加密不能提供可用性；
- PVE/libvirt/QEMU/Linux 自身漏洞需要依赖上游维护与受控升级；
- 流量软配额在 Host/usage incomplete 时默认 fail-open，可能产生超额使用；
- 发布 key 失陷需要人工 out-of-band re-anchor。

这些风险必须在部署与 SLA 中明确，不能用“已加密”“有 agent”或“有账本”过度承诺。

## 安全验证入口

每个威胁控制都必须由真实 HTTP/WS、SSH bootstrap/maintenance、手动配对、mTLS gRPC、PostgreSQL/TimescaleDB 和 Node Meter SQLite 路径验证，重点覆盖跨 Owner、CSRF/Origin、MFA/token revoke、host key 变化、配对过期/限速、控制证书吊销、任意 command/frame、Operation crash、console replay、secret consume、Meter outbox gap、release rollback 和 restore takeover。
