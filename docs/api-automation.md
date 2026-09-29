# API 自动化接入

API token 是直接操作凭据。调用方应在编写集成时了解每项操作的风险和副作用。已开放的业务 API 不要求 token 提供近期浏览器认证、确认文本、风险确认布尔值或临时人工批准；既有 token 在原有授权范围内直接适用。不新增危险动作 scope，不模拟浏览器登录，不保存 Cookie。

认证始终检查 token 的 hash、到期、撤销及所属账户；角色和用户生命周期变更仍沿用既有认证撤销规则。scope、角色、当前 Owner/委派、自助策略、destructive lock、Provider capability、Binding generation、资源锁和状态约束继续执行。API token 的 Audit 和 Operation actor 为实际 `api_token` 及 token ID。

账户会话、MFA、模拟登录、浏览器 Console 票据、token 自身管理、个人 SSH 公钥和邮件偏好仍使用其既有账户会话接口。它们不会因为直接业务 API 无需二次确认而获得新的机器授权。

## 权限与必要输入

| 动作 | 授权 | 必要输入与结果 |
| --- | --- | --- |
| 用户创建、角色和停用管理 | administrator，`users:write` | 用户字段/目标生命周期；账户停用不关停其 VM |
| 实例开通 | administrator/operator，`servers:read,servers:write` | Owner、不可变 Profile/Plan 修订、放置与必需网络资源；返回异步 Operation |
| Owner 变更 | administrator，`servers:write` | 空闲 VM 立即交接；本周期用量和额度一起转移，不重置 |
| Plan 变更 | administrator/operator，`servers:write` | 目标 Plan、实际生效边界及原因；保持历史归属与用量边界 |
| 启停及重启 | administrator/operator 或 Owner 自助策略，`servers:read,servers:write` | 空对象；后台真实状态、capability 和锁仍可拒绝 |
| 维护冻结/解除冻结 | administrator/operator，`servers:write` | `state=enabled/held`；不改变电源或用量事实 |
| 暂停/恢复 Guest | administrator/operator，`servers:write` | `suspend/unsuspend`；保存后端暂停策略并核对实际电源状态，仅 QEMU |
| 销毁 | administrator/operator，`servers:read,servers:write` | 空对象；普通用户没有销毁权限，token 不增加自助动作 |
| 重装、救援 | 现有角色及 Owner 自助策略，`servers:read,servers:write` | 不可变 Profile/Image 修订及对应必要参数；保留已有资源保护 |
| 备份恢复 | 现有角色、Owner 及 BackupPlan 策略，`servers:read,servers:write` | stopped 观测、revision/Binding、overwrite policy；用户恢复计划的 `confirmation_token` 是资源和修订绑定摘要，必须保留 |
| 改密与凭据读取 | 对应角色、Owner、自助策略及 `servers:write` | 改密的账号与生成/输入密码；当前 Owner 读取凭据，Operation secret 还检查实际发起者/用途/有效期 |
| Operation 查询 | `operations:read` 和现有资源读取权限 | 保存并查询 OperationID；正常运行、销毁重放同一幂等请求可返回原任务 |
| 用量导出 | 对应读取角色、`usage:read` | 读取 finalized Usage Cycle；不把未完成周期当作最终账单 |
| 维护发布 | administrator/operator，`servers:write` | 内容、时间和范围；不改变 Host maintenance 或实例电源 |

同一个 `Idempotency-Key` 绑定调用身份、方法、路径和输入。断网或未收到响应时重用原键，已排队、运行中及 `uncertain` 的 Operation 幂等记录不会因通常的保存期限到达而解除。重试读取原任务不重新执行。`Retry` 接口是显式创建新任务，不能用它取代结果查询。

## 服务生命周期

外部业务系统继续拥有订单、资金与外部服务号到平台 ServerID 的映射。平台不保存业务订单或建立额外适配平台。

1. 创建/关联用户，以管理员或运维 token 提交开通请求，保存 OperationID 和原幂等键。
2. 通过查询或签名 Webhook 跟进任务。`202` 仅表示已接收；只有 `succeeded` 才表示动作成功。
3. 暂停 QEMU Guest 时提交 `suspend` 并验证任务及电源结果；暂停策略阻止自动开机。维护冻结使用 `held`，仅冻结单实例的 Panel 新业务入口，不撤销已受理 Operation 或 Node 本地授权；已授权的 onboot 和救援到期收尾继续执行。两种操作均不停止计量。
4. 恢复暂停使用 `unsuspend`；若 Guest 已关机则保持关机，按需另行启动。解除维护冻结设为 `enabled`。终止前满足当前行政状态与 destructive lock 等条件，然后提交销毁请求。
5. `failed` 依据稳定错误码处理。普通电源执行结束但结果未确认时，以 `execution_result_unknown` 结束并释放占用；改密执行结束后同样允许提交新密码。`uncertain` 的后端任务或资源归属仍需对账。不得按请求超时自行释放外部服务映射或判定资源已删除。
6. 后端确认清理后才释放 Binding、IP、Volume 并建立 tombstone；用量事实按既有 finalize 流程完成后导出，订单金额由外部系统计算。

PVE 跨 node 迁移和显式 rebind 保持 ServerID。外部系统继续使用原实例 URL；任务结果返回新的 Binding 位置。Owner、套餐、用量与指定实例公告继续归属同一 Server。

常见错误为 `unauthorized`（失效凭据）、`forbidden`（角色/scope/资源权限或浏览器近期认证不满足）、`validation_failed`（输入）、`conflict/config_changed`（状态或修订改变）、`capability_missing`、`host_unreachable/provider_unavailable` 及 `operation_uncertain`。API token 无需确认不改变这些错误的含义。

## VirtFusion WHMCS Direct Provisioning

### 安装开通补丁

WHMCS 使用 VirtFusion Direct Provisioning 2.5 向 Virtoka 开通实例时，需要安装 [whmcs-service-ref.patch](../deploy/whmcs-service-ref.patch)。补丁只修改插件的 `lib/ModuleFunctions.php`，让 `POST /servers` 携带服务标识 `serviceRef`。无需修改 WHMCS 核心或 VF 服务端。只连接 VF 的站点可以跳过此补丁。

把补丁复制到 WHMCS 主机。将下面两个路径替换为实际路径，使用插件文件的所有者执行。先预检，成功后再应用并检查 PHP 语法。

```bash
whmcs_root=/path/to/whmcs
patch_file=/path/to/whmcs-service-ref.patch
cd "$whmcs_root/modules/servers/VirtFusionDirect" &&
  patch --dry-run --forward -p1 < "$patch_file" &&
  patch --forward -p1 < "$patch_file" &&
  php -l lib/ModuleFunctions.php
```

插件升级可能覆盖补丁。升级后检查 `lib/ModuleFunctions.php` 中的开通参数是否仍含 `serviceRef`。若已存在，无需重复应用。若预检失败，先核对插件版本和本地改动。

### 与 VF 8.0 共用插件

同一套 WHMCS 可为 VF 和 Virtoka 分别配置服务器记录。为产品指定目标服务器或只包含同一后端的服务器组，确保开通时有明确的 `serverid`。未指定时，插件会取第一条启用的 VirtFusionDirect 服务器记录，可能把订单发往错误的后端。

补丁会向两个后端都发送 `serviceRef`。VF 8.0 的开通接口忽略该字段，启用 API 日志时可能记录它。只有 Virtoka 使用它防止重复开通。补丁不改变换套餐、暂停、恢复、注销或登录请求。

### 配置 Virtoka 入口

Direct Provisioning 2.5 在 WHMCS 的服务器主机名后追加 `/api/v1`。Panel 的对应入口为 `/api/vf/v1`。在 WHMCS 专用虚拟主机内映射该前缀。以下示例假设 Panel 在回环地址监听 HTTP，配置的浏览器 origin 为 `https://panel.example.com`，可信代理为 `127.0.0.1/32`。

```nginx
location ^~ /api/v1/ {
    proxy_pass http://127.0.0.1:18006/api/vf/v1/;
    proxy_set_header Host panel.example.com;
    proxy_set_header X-Forwarded-Host panel.example.com;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header X-Forwarded-For $remote_addr;
    proxy_set_header X-Real-IP "";
    proxy_set_header Forwarded "";
}
location ~ ^/_imp/in/([0-9]+)/-$ {
    return 302 https://panel.example.com/admin/users/$1?impersonate=whmcs;
}
location = /token_authenticate/ {
    access_log off;
    return 302 https://panel.example.com/api/vf/v1/token_authenticate/?$args;
}
location = / {
    return 302 https://panel.example.com/;
}
```

WHMCS 的服务器密码填写 Panel 管理员签发的 API token，授权范围为 `users:read`、`users:write`、`servers:read`、`servers:write`。令牌的请求上限为每分钟 5000 次。同一来源地址每分钟累计 10 次认证失败后，后续请求返回 `429` 和 `Retry-After`。用户查找区分数字 `extRelationId` 和多实例模式的 `relStr`。客户登录跳转在 Panel 域名设置会话 cookie，登录票据有效期为 60 秒，只能兑换一次。代理应关闭该兑换路径的查询字符串日志。

| WHMCS 操作 | 方法与相对路径 | 成功状态 |
| --- | --- | --- |
| 查找、创建客户 | `GET /users/{ref}/byExtRelation`、`POST /users` | 200、201 |
| 重置客户登录密码 | `POST /users/{ref}/byExtRelation/resetPassword` | 201 |
| 登录实例控制台 | `POST /users/{ref}/serverAuthenticationTokens/{id}` | 200 |
| 开通、更新实例资料 | `POST /servers`、`GET /servers/{id}` | 201、200 |
| 更换套餐 | `PUT /servers/{id}/package/{package}` | 200 |
| 停用、恢复 | `POST /servers/{id}/suspend`、`POST /servers/{id}/unsuspend` | 204 |
| 注销 | `DELETE /servers/{id}` | 204 |

### 服务标识与开通重试

插件自动生成 `serviceRef`，格式为 `站点前缀:serviceid`。例如，单站点的服务 45 使用 `default:45`。同一订单中的不同服务各有独立的 `serviceid`，可以分别开通。

多个 WHMCS 站点连接同一个 Panel 时，在各站点插件目录中参照 `config/MultiInstance-example.php` 配置 `config/MultiInstance.php`。每个站点使用不同的 `prefix`，长度为 1 至 5 个字母或数字，以字母开头。前缀也用于查找客户，已有站点应保留原配置。单个 WHMCS 站点同时连接两种后端无需为此启用多实例模式。

[数据库基线](../db/migrations/0000.sql) 须从空库初始化。如果另行迁入已有 WHMCS 实例，需按服务编号、实例 ID 和原开通参数补齐 `vf_services` 映射后再放行开通。

| 开通情况 | 处理结果 |
| --- | --- |
| WHMCS 已保存服务关联 | 插件直接拦截重复开通，不发送创建请求 |
| Panel 已预留实例，WHMCS 尚未保存关联 | 用原参数重试，Panel 返回 `201` 和原实例，不重新选择套餐或交付配置 |
| 缺少 `serviceRef` 或格式错误 | Panel 返回 `422`，检查插件补丁和站点前缀 |
| 同一标识的参数冲突、实例已转让或已删除 | Panel 返回 `422`，核对原服务关联。注销后也不能复用原标识开通新实例 |

### 商品映射与实例管理

在 `vf_offers` 中将 WHMCS 的套餐、位置和可配置选项对应到已发布的 Panel 套餐版本、宿主机和交付配置版本。例如，以下映射定义套餐 12 在位置 3 的默认交付配置。套餐的 CPU、内存、流量、主盘大小、IPv4 数和进出站带宽与订单一致时，使用该默认项。自定义资源组合或存储、网络类型另建含对应选项的映射。所有位置应给同一套餐编号配置相同的默认套餐版本。将示例中的内部 ID 替换为实际值。仅允许使用有效的套餐和交付配置版本新开通。精确匹配的配置已退役时不回退到默认配置。交付配置选择虚拟化类型、存储和网络。CPU、内存、磁盘和 IP 配额取自所选套餐版本，应与该选项组合一致。

```sql
INSERT INTO vf_offers
    (package_id, hypervisor_group_id, options, plan_revision_id, host_id, profile_revision_id)
VALUES
    (12, 3, '{}', 'plan-revision-id', 7, 'profile-revision-id');
```

开通请求的 `traffic` 使用整数十进制 GB，`1 GB = 1,000,000,000` 字节。旧套餐继续按原已发布版本的字节额度计量。WHMCS 的 `Bandwidth` 选项和显式 `vf_offers.options.traffic` 使用套餐字节数换算后向下取整的 GB。`networkSpeedInbound` 和 `networkSpeedOutbound` 使用整数 `kB/s`，例如 `100 Mbps` 对应 `12500`。
有限流量小于 `1 GB` 的套餐不能通过 WHMCS 的整数选项开通。实例响应的 `traffic` 按十进制 GB 返回，允许小数，`0` 表示不限量。

开通和查询实例的响应按网卡顺序返回 `network.interfaces`。`ipv4` 逐个列出未释放的地址，包括整段分配的 `/24` 内仍占用的地址。`ipv6` 中单个地址的 `cidr` 为 128，委派前缀保留实际长度。

Direct Provisioning 的 `ChangePackage` 只发送带实例编号和目标套餐编号的 `PUT`，请求体为空。换配从请求受理时生效。当期流量已用字节和截止时间保留。未安装实例立即更新预留。已安装实例按后端配置 CPU、内存和系统盘扩容。Native 在下一次从 Panel 启动或重启时应用已保存的硬件配置，PVE 的在线变更由宿主机决定是否需要冷启动。已有磁盘、IP 或限速超出目标套餐时返回 `422`。目标套餐允许沿用现有网卡和磁盘 I/O 限速时，`info` 会说明保留项。

WHMCS 注销受理后，实例立即对客户和被授权用户隐藏，单点登录失效。管理员可在 5 分钟内从 Panel 任务详情取消注销，恢复原有访问权限。过期后，已安装实例走销毁流程，待安装实例释放预留的地址和容量。

WHMCS 暂停已安装的 QEMU 实例时，Node 关闭自动启动并关机。恢复服务会解除暂停策略。管理员确认后在新标签页以目标用户身份打开用户界面，沿用 Panel 的管理员会话。

开通时 Panel 预留资源并返回实例编号，客户登录后选择镜像首次安装。安装期间仍可查询预留的宿主机和套餐，不能重复提交安装。模块展示的 ID 是 Panel 的实例编号。WHMCS 已有关联使用旧 VF 编号时，需要先核对外部客户引用和实例对应关系。
