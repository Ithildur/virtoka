# Panel 数据表责任

服务通知复用 `maintenances` 的版本化 `spec_json`，新增 `kind` 与 `read_policy`，旧数据分别按 maintenance、remember 解释。`notice_recipients` 固定 abuse 发布时的 Server/Owner 关系，当前有效受众按稳定 ServerID 和当前归属判断。浏览器已读不入库，不作为邮件送达或用户确认事实。参见 [服务通知](notices.md)。

[`0000.sql`](../db/migrations/0000.sql) 是 PostgreSQL 空库基线。Panel、发布清单和备份清单的架构版本从 0 开始。`releases` 以产品版本号为主键，构建元数据不同但 SemVer 优先级相同的版本不能重复导入。`release_trust_records` 的序号只用于签名密钥轮换。Goose 保留序号 0 表示未执行迁移，首次应用基线的内部序号为 1。

应用 schema 与数据库由 root-only migration owner 持有。Panel runtime role 不拥有任何 schema 对象，只获得现有及未来业务表的 DML、序列使用、只读投影，以及固定 `drop_usage_chunks_before(TIMESTAMPTZ)` 边界；该函数只能对 `usage_records` 使用应用确认的安全水位，不能调用任意 TimescaleDB 管理操作。

## 平台、凭据与恢复

保留。它们拥有单 Panel lineage、恢复接管、密钥轮换和运行状态，不由 PostgreSQL 系统表替代。

- `platform_state`
- `restore_takeover_hosts`
- `credential_key_rotations`
- `controller_leases`
- `system_settings`

## 内部 Source、Host 与控制身份

保留。`providers` 是与 Host 一对一的内部 Source，Host 是公开的调度和 Node 身份边界；健康、容量、
控制证书与拓扑事实生命周期不同，不能合并为一张宽表。PVE cluster identity 只为拓扑、VMID、后端
分配和节点间迁移提供协调范围，不参与后端唯一键，也不形成产品资源。

- `providers`
- `hosts`
- `host_traffic_policy_revisions`
- `host_capacities`
- `host_health`
- `host_identities`
- `host_control_identities`
- `host_default_revisions`
- `host_default_heads`
- `provider_topologies`
- `pve_host_facts`
- `native_host_facts`
- `backend_inventory`
- `pve_storage_inventory`
- `pve_network_inventory`
- `native_network_inventory`
- `media_inventory`

Host、Provider 和 StoragePool 的 `capabilities`、PVE 的 CPU 类型及存储内容使用 `text[]`。
Host 的 `object_drivers` 和 `pbs_supported` 供备份仓库列表与调度器共同判断可用性。

`native_host_facts.cpu_model` 是宿主机上报的 CPU 展示名称。迁移校验使用 libvirt 报告的 `host_cpu_*` 字段。
`host_cpu_features` 的 NULL 和空数组对应不同的 CPU 摘要。各机型的嵌套能力仍保存在 `machine_capabilities_json`。

`hosts` 直接保存 `vcpu_limit`、`memory_limit_bytes` 和 `storage_limit_bytes`，用于约束该 Host 上未释放
资源预留的总量；零值表示不设置对应调度上限。`host_capacities` 只保存 Node 观测到的物理 CPU、内存和
观测版本，不复制或派生可编辑策略。PVE inventory 中 active、enabled 且声明 `images`/`rootdir`
content 的存储自动形成 StoragePool 稳定引用；Native 只使用管理员授权的 StorageLocation。
每个目标独立保存容量和余量，不从 Host 发现结果汇总出另一份存储容量。

Host 移除检查以固定仓库版本和原 Binding 保护历史 VM 备份。空存储在移除事务中
逻辑退役，不删除物理文件；仓库退役只禁止新备份，不取消历史备份的固定凭据和执行路径。
`native_hardware_changes` 保存未应用目标并引用不可变保存回执。配置变更的 `vcpus`、`memory_bytes`、
`storage_bytes` 和 `nics` 用于校验套餐限额，保存时不产生资源预留。
`native_hardware_applications` 关联管理端启动/重启，`native_hardware_steps` 关联已有执行 Operation。
`native_hardware_changes.target_json` 保存每个磁盘/网卡/光驱插槽的最终目标，现有设备的
`change_key` 使用稳定设备身份。分配出的设备及地址身份在可信完成时写回目标；设备目标全部达到才
设置 `applied_at`。重装也可作为应用父任务，增加 `reinstalling` 阶段；不改变原 Binding 身份契约。
待应用光驱的 `image_copy_id` 固定本次应用使用的宿主机副本。所有选中副本就绪后才能停机，应用结束或失败时释放临时引用。
普通硬件在停机后应用，成功后按目标值结算；允许在线执行的 Host-default rollout 仍保留运行值与
持久配置的最大预留，库存确认后再收敛。普通配置逐指标丢弃以新保存回执替换目标；设备字段丢弃
修改目标并写审计，两者都不覆盖旧任务输入。

IPAM 在 Node 确认撤权后释放地址。Native 将待删除的授权从 Host 策略快照中排除。
PVE 在 Guest 防火墙中按网卡维护 `ipfilter-netN`，LXC 同步移除宿主机配置中的隐式授权。
系统级紧急封禁独立下发到 Host。

`hosts` 还保存 KSM 的有效值、可空单机覆盖和两级 revision。可空覆盖是唯一继承表达：`NULL` 跟随
全局 `ksm_enabled`，布尔值固定单机选择。`host_health` 保存 Node 观测到的当前系统负载、KSM 内核支持、
持久服务策略、当前扫描状态和具体错误码，不把 KSM 复制成 Host 生命周期或通用健康等级。

`hosts.ssh_address` 与 `ssh_port` 是一组可选事实：SSH 接入时必须同时存在；改用手动出站接入时，在完成
Enrollment 的同一事务清除未采用的地址、host key 和 pending maintenance identity。短时 Node 配对窗口不属于业务状态机，也不新增表；它只存在于单 active Panel 进程内，持久化层仅保存
正常的 pending/active `host_control_identities` 与 Audit。

## 用户、认证与协作权限

保留。用户身份、认证凭据、会话、MFA、API token、Group 成员关系和 Server 委派是独立安全事实。

- `users`
- `user_passwords`
- `user_ssh_keys`
- `mfa_credentials`
- `mfa_recovery_codes`
- `mfa_enrollment_challenges`
- `web_sessions` 保存浏览器登录及轮换凭据。
- `api_tokens`
- `groups`
- `group_memberships`
- `group_invitations`
- `server_assignments`
- `server_delegations`

`server_assignments` 和 `server_entitlements` 使用半开有效区间。实例销毁时截断仍有效的区间；尚未生效的计划保留原 ID、Owner/Plan 与开始时间，以 `cancelled_at` 记录取消时间，并令 `effective_until = effective_from`。空区间不参与任何时点的归属或权益计算，不删除或伪造历史。
Owner 仅立即转移，当前 Usage Cycle 的 owner_id 随之变化，计数、额度和时间边界保持不变。Plan 换配时关闭旧 entitlement 并立即建立新 entitlement，更新当前开放周期的额度。周期保留起始套餐快照、已用流量及原结束时间。

## 套餐、交付与备份计划

保留。Draft、不可变 Revision、retirement event 和当前业务对象承担不同的发布生命周期，不能用可变 JSON 覆盖历史。

- `plans`
- `plan_drafts`
- `plan_revisions`
- `plan_revision_retirements`
- `backup_plans`
- `backup_plan_drafts`
- `backup_plan_revisions`
- `backup_plan_revision_retirements`
- `provisioning_profiles`
- `provisioning_profile_drafts`
- `provisioning_profile_revisions`
- `provisioning_profile_revision_networks`
- `provisioning_profile_revision_retirements`
- `server_backup_plan_assignments`
- `server_backup_schedule_revisions`

## Server、Binding 与配置事实

保留。不可复用的稳定 Server 身份、后端位置、当前后端 incarnation、运行观测和 Native
配置 revision 必须分别建模。

- `servers`
- `server_entitlements`
- `server_bindings`
- `observed_servers`
- `native_config_revisions`
- `native_config_heads`
- `native_config_rollouts`

`observed_servers.observed_at` 是电源状态的观测时间，`inventory_observed_at` 是资源配置的观测时间。仅收到电源采样时，资源配置观测时间为空或保持原值。

## Operation、幂等与秘密交付

保留。Operation 是控制面状态机；dispatch、资源锁、幂等结果、短期 secret、步骤和日志有独立清理及不可变约束。

- `operations`：执行事实与 `reviewed_at` 处理时间分开；终态只允许首次记录处理时间，执行结果保持不可变。
- `operation_dispatches`
- `operation_resources`
- `operation_locks`
- `idempotency_records`
- `command_receipts`
- `operation_secrets`
- `operation_steps`
- `operation_logs`
- `guest_credentials`
- `rescue_sessions`

`operation_secrets` 只保存 credential-keyring 加密的 purpose-bound 输入或输出；初始密码明文不进入
`operations`、`operation_dispatches` 或 Node journal。Provider 确认接收初始化配置后擦除 input
ciphertext。`guest_credentials` 保存 Server、Owner、Binding generation、用户名与交付状态；可重复查看的
initial/password-reset output 继续以 `until_replaced` 密文存放，直到下一代凭据、重装、Owner 转移或
Server 销毁取代它。
初始凭据没有时间期限，新 initial credential 的 expires_at 为 NULL。旧密文的 expiry 保留为 AAD 元数据，但不再控制初始执行输入的读取期限。其他用途仍要求明确期限。

## 数据传输与迁移

保留。可恢复对象传输、Native 冷迁移和 hybrid migration 不是同一种状态机；resolution/cleanup/volume target 是崩溃恢复证据。`migration_retentions` 只保存 Binding 切换后当前仍保留源端副本的事实，删除成功即移除；历史由 Operation 和 Audit 保存。

- `data_transfers`
- `data_transfer_cleanups`
- `migration_artifact_cleanups`：已结束迁移的临时文件清理回执与退避重试；不创建 VM Operation 或锁，完成记录防止重复入队。
- `cross_provider_migrations`
- `cross_provider_migration_nics`
- `native_migrations`
- `live_migration_sessions`
- `live_migration_resolution_policies`
- `live_migration_resolution_cleanups`
- `live_migration_volume_targets`
- `migration_retentions`

## 网络、地址与安全策略

保留。`server_networks` 视图只包含活跃的 `public` 和 `private` 网络。网卡可以没有地址池，委派池必须关联 IPv6 中转地址池。Network 是 Provider 范围的逻辑网卡网络，`network_prefixes` 是归属 AvailabilityZone 的 IP 组，IPv4 与 IPv6 使用同一张表并以显式 `family` 区分。IPv4 和 IPv6 普通地址池的 CIDR 与已导入地址范围按段保存，单地址范围使用相同表结构；实际挂载后才进入 `ip_assignments`。IPv6 委派池保存父级 CIDR 和子网长度，实际分配的子网进入 `prefix_delegations`。IPv6 中转地址和委派前缀内的业务地址都保存在 `ip_assignments`，通过 `prefix_id` 分别关联地址池和委派池。委派池内的地址不单独计入套餐配额。Host 落地、NIC placement、版本化防火墙和紧急 deny 具有不同所有者与审计周期。

- `reverse_dns_providers`
- `networks`
- `network_prefixes`
- `network_ip_ranges`
- `network_ip_reservations`
- `network_host_bindings`
- `host_nic_policy_sequences`
- `firewall_policies`
- `firewall_policy_revisions`
- `firewall_policy_assignments`
- `emergency_network_blocks`
- `emergency_network_block_approvals`
- `emergency_network_block_revocations`
- `server_nics`
- `nic_placements`
- `ip_assignments`
- `prefix_delegations`
- `reverse_dns_requests`
- `reverse_dns_revocations`

## 存储、镜像与媒体

保留。PVE pool、Native location、Volume、内容寻址镜像、实际副本和挂载媒体不是可互换的数据。

- `storage_pools`
- `storage_locations`
- `volumes`
- `image_subscriptions`
- `catalog_images`
- `image_revisions`
- `image_revision_sources`
- `image_copies`
- `volume_image_refs`
- `server_media_assignments`

`image_subscriptions` 按源保存公开 HTTPS 根地址、Ed25519 公钥、同步开关、最近检查与成功时间，以及已接受的 `sequence` 和 manifest 摘要。

`catalog_images` 用 `(subscription_id, upstream_key)` 唯一标识订阅镜像，手动导入的镜像两列均为空。名称在各订阅内唯一，手动镜像共享独立的名称空间。管理员通过镜像的 `enabled` 控制新任务的选择，暂停订阅不改变此开关。

同一订阅镜像的内容变更只向 `image_revisions` 追加不可变
Revision，`catalog_images.current_revision_id` 指向签名目录本次指定的内容，不以最大的修订号推断。
历史 Revision 和 Profile 引用保留；订阅镜像的 Profile 引用在执行时解析到对应缓存，Operation 固定实际使用的 Revision。
`image_revision_sources` 只保存加密的
source URL 和内容预期；数据库不保存镜像字节。

`image_copies` 以 `(revision_id, storage_pool_id)` 或 `(revision_id, storage_location_id)` 唯一表示一个实际
目标副本，不增加 Provider 专用副本表。PVE 本地池、Native location 由所属 Host 拉取；PVE
共享池仍只有一个副本事实，Panel 为当次 Operation 选择可访问 Host。实际镜像从加密来源由
Node 直接下载到该存储；Panel 和 PostgreSQL 都不缓存、代理或中转内容字节。
`operation_id` 保留导入任务及后端所有权来源；`delete_operation_id` 唯一关联当前删除任务，
且仅在 `deleting` 状态有值。删除失败时清除此关联并恢复 ready，成功时删除副本记录。
订阅缓存优先选取该存储已校验的当前 Revision，创建和重装可在替换完成前使用最近校验的旧副本。`checked_at` 记录每周检查时间。签名目录撤回内置项时，`lifecycle` 变为 `retired`，重新发布时恢复 `active`，管理员设置的 `enabled` 独立保存。
禁用、下架或替换成功后，Panel 通过 ImageDelete 回收无引用的旧副本。已完成完整克隆的磁盘独立于缓存，仍依赖旧副本的磁盘、操作、光驱及救援会话继续保护该副本。

## 对象端点与备份

保留。Endpoint/Repository 的可变身份和不可变 revision 分离；Backup 与资源引用承担恢复、验证和 retention 约束。

- `object_endpoints`
- `object_endpoint_revisions`
- `backup_repositories`
- `backup_repository_revisions`
- `backups`

## 编排、资源预留与导入

保留。预留、binding intent、后端 allocation、VMID lease 和导入卷是并发编排的冲突边界。

- `resource_reservations`
- `binding_intents`
- `backend_allocations`
- `pve_import_disks`
- `native_import_volumes`
- `pve_allocator_leases`
- `pve_placement_volumes`
- `native_import_candidates`
- `native_provider_artifacts`
- `native_recovery_bundles`
- `native_nic_security_policies`
- `native_normalization_plans`
- `native_normalization_volumes`

## 流量计量、结算与证据

保留。`usage_records` 改为 hypertable；其余表分别拥有来源 incarnation、ACK、缺口、完整性、周期、结算和可验证压缩证据，不能由普通 Timescale aggregate 取代。

- `meter_sources`
- `usage_readiness`
- `usage_readiness_nics`
- `usage_records`
- `usage_ack_watermarks`
- `usage_gaps`
- `usage_rejections`
- `meter_integrity_events`
- `usage_cycles`
- `usage_cycle_sources`
- `meter_boundary_plans`
- `usage_adjustments`
- `usage_line_items`
- `usage_intervals`
- `usage_rollups`
- `usage_counter_heads` 保存每个计量源最新入账的绝对计数，与原始记录、账期和 ACK 同事务推进。补写较早的序号不会回退最新计数。
- `usage_counter_anchors` 保存历史汇总边界上的绝对计数，用于删除旧分块后的历史查询。

## 审计与通知交付

保留。Audit、Outbox 及各渠道 delivery 是不同可靠性边界；配置和用户偏好也不能与交付队列混表。

- `audit_events` 记录操作人。模拟登录时同时记录管理员和目标用户 ID。
- `outbox_events`
- `webhook_endpoints`
- `webhook_deliveries`
- `mail_settings`
- `mail_template_overrides`
- `user_mail_preferences`
- `mail_deliveries`

## 指标、调度与发布更新

保留。`metric_samples` 改为 hypertable；调度水位、Release 信任链和更新事务仍是普通 PostgreSQL 控制面事实。

- `scheduler_watermarks` 每个周期任务只保存一个下次运行时间，用于计算调度延迟。
- `metric_samples`
- `release_trust_records`
- `releases`
- `update_transactions`
- `update_hosts`

## Schema 边界

- EiluneKit 和 Goose 管理 schema 版本、迁移记录和并发迁移锁。
- `metric_samples` 与 `usage_records` 使用 TimescaleDB hypertable。指标查询直接读取 `metric_hourly` 和 `metric_daily` 连续聚合，先用 `NUMERIC` 计算整数商，再将平均值转为 `BIGINT`。

## 计划维护

- `maintenances`：当前状态、内容与 Host/VM 选择规则、版本和实际起止事实。
- `maintenance_revisions`：不可变的内容/状态版本与操作者。
- `maintenance_affected`：最近核对的当前实例/Owner 投影。
- `maintenance_notifications`：通知受众快照及 outbox 引用，独立于后续 Owner 和 Host 放置变化。

数据与投递边界见 [计划维护](maintenance.md)。
