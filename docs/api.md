# Virtoka HTTP API v1

本文记录当前程序实际挂载的公开 HTTP 契约。端点所属模块通过 EiluneKit v0.4.3 Blueprint 声明路由、请求和响应；组合后的业务声明用于 `routes.NewHandler` 构建及 [OpenAPI 3.1](openapi.json) 生成。运行时从 GET 派生未显式声明的 HEAD，复用相同鉴权和处理函数，保持请求方法且不返回正文；派生路由不重复导出业务 operation。`cmd/http-contract` 使用 [路由契约清单](http-routes.txt) 核对公开路由。新增、删除或重命名公开路径时必须同步修改清单与本文。

Kit 管理底层 chi 路由器。全局安全中间件覆盖匹配成功和失败的请求，项目注入认证及错误响应。路径兼容边界保留分段解码、规范路径 307 和原始查询字符串；处理函数读取原始 URL 与解码后的路径参数。API 前缀内不存在的端点或方法返回项目 JSON 404，health 的方法不匹配返回带 Allow 的 405。Session、MFA、CSRF、资源授权、严格 JSON 和请求 ID 仍由项目执行。

编码斜杠 `%2F` 是路径参数内容，不是路径层级分隔符；独立的 `%2F` 段也匹配参数，其解码值为 `/`。受保护端点先执行认证，再执行资源标识校验与授权：例如匿名访问 `/api/v1/servers/%2F` 返回 JSON 401。路径匹配不代表资源标识有效或调用者有权访问资源。

前端 API 类型由 OpenAPI 生成，`web/src/api/types.ts` 保留页面使用的类型名和授权投影视图；`client.ts` 负责 CSRF、超时、登录跳转及显式重放键透传。更新契约时执行 `go run ./cmd/http-contract -write`，然后在 `web` 下执行 `bun run api:generate`；`make contract-check` 检查产物漂移。新增端点须声明成功响应、请求体以及使用的查询参数和幂等键。类型的自定义 JSON 表达、枚举和互斥字段通过项目内 JSON Schema hooks 描述。

认证、角色/scope/Owner 授权、近期认证、模拟登录、严格 JSON、代理信任和错误响应由项目实现。OpenAPI 的 security 描述认证方式，不替代业务授权；Cookie 写请求还要求配置的 HTTPS Origin 及服务端绑定的 CSRF 校验。WebSocket 文档描述握手，二进制会话协议仍由 Console 实现负责。

## 基本约定

- API base path 为 `/api/v1`；存活和就绪检查位于 `/health/*`。
- 静态页面只服务配置的当前版本目录：带扩展名的缺失资源返回 404，不回退到上一版文件；无扩展名的页面路径返回当前 SPA 入口。更新前打开的页面若仍引用旧资源，需要刷新。
- JSON 请求使用 `Content-Type: application/json`，字段名区分大小写；未知字段、重复键、非法 UTF-8、显式 `null` 和尾随 JSON 会被拒绝。
- HTTP JSON 使用 Go JSON v2 规则。未省略的普通 nil slice/map 分别输出 `[]`/`{}`，`[]byte` 使用 Base64 字符串；响应不附加换行、不额外转义 HTML 字符，对象键顺序不作保证。可选数值与布尔字段以 `omitzero` 表达省略零值，显式提供的指针值保留。
- 签名、摘要、幂等输入和节点持久化数据继续使用既有编码契约；HTTP JSON 编码不改变历史 release、Catalog 或 Operation 的校验值。
- 时间使用 RFC 3339。
- 每个响应返回服务端生成的 `X-Request-ID`；客户端提供的同名头不覆盖服务端标识。
- 后端引用只出现在经过授权的技术详情中；普通资源关系使用平台 ID。
- API 令牌的 `last_used_at` 是诊断时间，按五分钟间隔采样。令牌行忙时跳过本次采样，后续请求仍可记录使用时间。

<!-- http-wire-contract:start -->
## 共享 Wire Contract（生成）

当前 contract version 为 19。Go transport DTO 是运行时编码事实，本节记录共享 primitive 和稳定错误码。完整路由与 DTO schema 见同目录的 openapi.json。

- 无符号 byte quantity 使用十进制 JSON string；不能使用 JSON number 或浮点数。
- Cursor page 固定为 {"items":[],"next_cursor":"..."}；没有下一页时省略 next_cursor。
- 稳定 HTTP error code 为：`unauthorized`、`incorrect_current_password`、`mfa_choice_required`、`forbidden`、`invalid_request`、`recent_authentication_required`、`validation_failed`、`not_found`、`conflict`、`host_interface_in_use`、`pve_migration_network`、`pve_migration_nic_unsupported`、`native_migration_ip_change`、`pve_migration_ip_change`、`pve_migration_ip_change_offline`、`pve_migration_ip_change_unsupported`、`virtfusion_version_unknown`、`virtfusion_version_too_old`、`virtfusion_version_unsupported`、`virtfusion_native_filters`、`virtfusion_rules_unavailable`、`tenant_firewall_requires_native`、`serial_console_busy`、`serial_console_unavailable`、`capacity_exceeded`、`capability_missing`、`node_reenrollment_required`、`node_start_failed`、`node_state_incompatible`、`node_release_incompatible`、`host_offline_confirmation_required`、`node_initialization_failed`、`ssh_authentication_failed`、`ssh_endpoint_unreachable`、`ssh_protocol_invalid`、`config_changed`、`provider_unavailable`、`host_unreachable`、`operation_uncertain`、`secret_expired`、`maintenance_mode`、`not_ready`、`update_running`、`already_current`、`update_unavailable`、`rate_limited`、`internal_error`。

错误响应固定为：

```json
{
  "error": {
    "code": "validation_failed",
    "message": "request is invalid",
    "request_id": "request_wire_contract"
  }
}
```

<details>
<summary>HTTP 路由清单</summary>

```text
GET    /api/vf/v1/users/{ref}/byExtRelation
POST   /api/vf/v1/users
POST   /api/vf/v1/users/{ref}/byExtRelation/resetPassword
POST   /api/vf/v1/users/{ref}/serverAuthenticationTokens/{id}
GET    /api/vf/v1/servers/{id}
POST   /api/vf/v1/servers
GET    /api/vf/v1/token_authenticate/
POST   /api/vf/v1/servers/{id}/suspend
POST   /api/vf/v1/servers/{id}/unsuspend
DELETE /api/vf/v1/servers/{id}
PUT    /api/vf/v1/servers/{id}/package/{package}
GET    /api/v1/remote-console/{assignmentID}
GET    /health/live
GET    /health/ready
POST   /api/v1/auth/login
POST   /api/v1/auth/mfa/enrollment
POST   /api/v1/auth/mfa/enrollment/confirm
GET    /api/v1/auth/session
POST   /api/v1/auth/session/impersonate
POST   /api/v1/auth/session
POST   /api/v1/auth/session/verify
GET    /api/v1/auth/profile
PATCH  /api/v1/auth/profile
POST   /api/v1/auth/password
POST   /api/v1/auth/logout
POST   /api/v1/auth/tokens
GET    /api/v1/auth/tokens
DELETE /api/v1/auth/tokens/{tokenID}
GET    /api/v1/auth/ssh-keys
POST   /api/v1/auth/ssh-keys
DELETE /api/v1/auth/ssh-keys/{keyID}
GET    /api/v1/auth/notifications
PUT    /api/v1/auth/notifications
GET    /api/v1/availability-zones
POST   /api/v1/availability-zones
PATCH  /api/v1/availability-zones/{zoneID}
GET    /api/v1/backend-inventory/{inventoryID}/import-preview
POST   /api/v1/backend-inventory/{inventoryID}/import
POST   /api/v1/backup-plan-revisions/{revisionID}/retire
GET    /api/v1/backup-plans
POST   /api/v1/backup-plans
GET    /api/v1/backup-plans/{planID}
GET    /api/v1/backup-plans/{planID}/draft
PATCH  /api/v1/backup-plans/{planID}/draft
POST   /api/v1/backup-plans/{planID}/publish
GET    /api/v1/backup-plans/{planID}/revisions
GET    /api/v1/backup-repositories
POST   /api/v1/backup-repositories
GET    /api/v1/backup-repositories/{repositoryID}
GET    /api/v1/backup-repositories/{repositoryID}/revisions
POST   /api/v1/backup-repositories/{repositoryID}/revisions
GET    /api/v1/backups/retained
POST   /api/v1/catalog-image-batches/delete
GET    /api/v1/catalog-images
POST   /api/v1/catalog-images
GET    /api/v1/catalog-images/{imageID}
PATCH  /api/v1/catalog-images/{imageID}/enabled
DELETE /api/v1/catalog-images/{imageID}
GET    /api/v1/catalog-images/{imageID}/revisions
GET    /api/v1/catalog-images/{imageID}/revisions/{revisionID}
POST   /api/v1/catalog-images/{imageID}/imports
GET    /api/v1/console/{consoleID}
GET    /api/v1/dashboard
GET    /api/v1/firewall-policies
POST   /api/v1/firewall-policies
GET    /api/v1/firewall-policies/{policyID}/revisions
POST   /api/v1/firewall-policies/{policyID}/revisions
GET    /api/v1/firewall-policies/{policyID}/revisions/{revisionID}
GET    /api/v1/firewall-policies/{policyID}/revisions/{revisionID}/rollout-impact
POST   /api/v1/firewall-policies/{policyID}/revisions/{revisionID}/rollouts
GET    /api/v1/firewall-policy-assignments/{scope}/{scopeID}
PUT    /api/v1/firewall-policy-assignments/{scope}/{scopeID}
GET    /api/v1/firewall-policy-assignments/{scope}/{scopeID}/rules
PUT    /api/v1/firewall-policy-assignments/{scope}/{scopeID}/rules
GET    /api/v1/group-invitations
POST   /api/v1/group-invitations/{invitationID}/response
GET    /api/v1/groups
POST   /api/v1/groups
GET    /api/v1/groups/{groupID}
PATCH  /api/v1/groups/{groupID}
POST   /api/v1/groups/{groupID}/close
GET    /api/v1/groups/{groupID}/memberships
POST   /api/v1/groups/{groupID}/memberships/{userID}/role
DELETE /api/v1/groups/{groupID}/memberships/{userID}
GET    /api/v1/groups/{groupID}/invitations
POST   /api/v1/groups/{groupID}/invitations
DELETE /api/v1/groups/{groupID}/invitations/{invitationID}
GET    /api/v1/groups/{groupID}/delegations
PUT    /api/v1/groups/{groupID}/servers/{serverID}/delegations
POST   /api/v1/groups/{groupID}/owner-restore
POST   /api/v1/host-batches/{action}
GET    /api/v1/hosts
POST   /api/v1/hosts
GET    /api/v1/hosts/settings
PATCH  /api/v1/hosts/{hostID}/availability-zone
PATCH  /api/v1/hosts/{hostID}/management-endpoint
PATCH  /api/v1/hosts/{hostID}/enrollment
POST   /api/v1/hosts/{hostID}/enrollment/host-key/probe
POST   /api/v1/hosts/{hostID}/enrollment/host-key/confirm
POST   /api/v1/hosts/{hostID}/enrollment/install
POST   /api/v1/hosts/{hostID}/pairing
GET    /api/v1/hosts/{hostID}/pairing
DELETE /api/v1/hosts/{hostID}/pairing
POST   /api/v1/hosts/{hostID}/manual-package
POST   /api/v1/hosts/{hostID}/control-identity-repairs
POST   /api/v1/hosts/{hostID}/identity-rotations
PATCH  /api/v1/hosts/{hostID}/maintenance
POST   /api/v1/hosts/{hostID}/remove
PATCH  /api/v1/hosts/{hostID}
PATCH  /api/v1/hosts/{hostID}/enabled
GET    /api/v1/hosts/{hostID}
GET    /api/v1/hosts/{hostID}/health
GET    /api/v1/hosts/{hostID}/virtualization
GET    /api/v1/hosts/{hostID}/inventory
GET    /api/v1/hosts/{hostID}/resource-options
GET    /api/v1/hosts/{hostID}/network-interfaces
GET    /api/v1/hosts/{hostID}/network-configuration
PUT    /api/v1/hosts/{hostID}/network-configuration
DELETE /api/v1/hosts/{hostID}/network-configuration
POST   /api/v1/hosts/{hostID}/network-configuration/apply
GET    /api/v1/hosts/{hostID}/network-mappings
GET    /api/v1/hosts/{hostID}/meter
POST   /api/v1/hosts/{hostID}/meter/integrity-events/{eventID}/resolve
GET    /api/v1/hosts/{hostID}/meter/history
GET    /api/v1/hosts/{hostID}/removal-blockers
PATCH  /api/v1/hosts/{hostID}/capacity-policy
PATCH  /api/v1/hosts/{hostID}/ksm-policy
PATCH  /api/v1/hosts/{hostID}/virtualization-defaults
PATCH  /api/v1/hosts/{hostID}/settings
PATCH  /api/v1/hosts/{hostID}/traffic-policy
GET    /api/v1/hosts/{hostID}/default-revisions/current
POST   /api/v1/hosts/{hostID}/default-revisions
POST   /api/v1/hosts/{hostID}/refresh
GET    /api/v1/hosts/{hostID}/metrics
POST   /api/v1/hosts/{hostID}/storage-location-probes
GET    /api/v1/image-subscriptions
POST   /api/v1/image-subscriptions
POST   /api/v1/image-subscriptions/{subscriptionID}/sync
PATCH  /api/v1/image-subscriptions/{subscriptionID}/enabled
POST   /api/v1/image-copy-batches/delete
GET    /api/v1/image-revisions/{revisionID}/copy-targets
POST   /api/v1/image-revisions/{revisionID}/copies
GET    /api/v1/ip-groups
PATCH  /api/v1/ip-groups/{ipGroupID}/availability-zone
PATCH  /api/v1/ip-groups/{ipGroupID}/assignment-mode
GET    /api/v1/network-policies/baseline
GET    /api/v1/networks/emergency-blocks
POST   /api/v1/networks/emergency-blocks
GET    /api/v1/networks/emergency-blocks/{blockID}
POST   /api/v1/networks/emergency-blocks/{blockID}/approval
POST   /api/v1/networks/emergency-blocks/{blockID}/revocation
GET    /api/v1/networks
POST   /api/v1/networks
GET    /api/v1/networks/{networkID}
POST   /api/v1/networks/{networkID}/prefixes
GET    /api/v1/networks/{networkID}/prefixes/{prefixID}
PUT    /api/v1/networks/{networkID}/prefixes/{prefixID}
DELETE /api/v1/networks/{networkID}/prefixes/{prefixID}
POST   /api/v1/networks/{networkID}/delegation-prefixes
POST   /api/v1/networks/{networkID}/prefixes/{prefixID}/ranges
POST   /api/v1/networks/{networkID}/prefixes/{prefixID}/reservations
DELETE /api/v1/networks/{networkID}/prefixes/{prefixID}/reservations/{reservationID}
PUT    /api/v1/networks/{networkID}/host-bindings/{hostID}
DELETE /api/v1/networks/{networkID}/host-bindings/{hostID}
PUT    /api/v1/node-pairing/identity
PUT    /api/v1/node-pairing/completion
GET    /api/v1/notices
POST   /api/v1/notices
POST   /api/v1/notices/preview
GET    /api/v1/notices/inbox
GET    /api/v1/notices/{noticeID}
GET    /api/v1/notices/{noticeID}/audience
GET    /api/v1/notices/{noticeID}/revisions
GET    /api/v1/notices/{noticeID}/deliveries
POST   /api/v1/notices/{noticeID}/{action}
GET    /api/v1/notifications/webhooks
POST   /api/v1/notifications/webhooks
POST   /api/v1/notifications/webhooks/{webhookID}/state
GET    /api/v1/notifications/email
PUT    /api/v1/notifications/email
GET    /api/v1/notifications/email/templates
PUT    /api/v1/notifications/email/templates/{eventKind}/{locale}
DELETE /api/v1/notifications/email/templates/{eventKind}/{locale}
GET    /api/v1/object-endpoints
POST   /api/v1/object-endpoints
GET    /api/v1/object-endpoints/{endpointID}
GET    /api/v1/object-endpoints/{endpointID}/revisions
POST   /api/v1/object-endpoints/{endpointID}/revisions
GET    /api/v1/operations
GET    /api/v1/operations/{operationID}
GET    /api/v1/operations/{operationID}/steps
POST   /api/v1/operations/{operationID}/secret-claims
POST   /api/v1/operations/{operationID}/cancel
POST   /api/v1/operations/{operationID}/retry
POST   /api/v1/operations/{operationID}/review
POST   /api/v1/operations/{operationID}/resolve-not-executed
GET    /api/v1/operations/{operationID}/execution
POST   /api/v1/operations/{operationID}/resolve-deletion
POST   /api/v1/operations/{operationID}/retain-volume
POST   /api/v1/operations/{operationID}/resolve-migration
GET    /api/v1/options/install-resources
GET    /api/v1/options/install-images
GET    /api/v1/options/backup-plan-revisions
GET    /api/v1/options/plan-revisions
GET    /api/v1/options/profile-revisions
GET    /api/v1/options/profile-storages
GET    /api/v1/options/profile-resources
GET    /api/v1/options/servers
GET    /api/v1/options/users
GET    /api/v1/options/users/{userID}/ssh-keys
POST   /api/v1/plan-revisions/{revisionID}/retire
GET    /api/v1/plans
POST   /api/v1/plans
GET    /api/v1/plans/{planID}
GET    /api/v1/plans/{planID}/draft
PATCH  /api/v1/plans/{planID}/draft
POST   /api/v1/plans/{planID}/publish
GET    /api/v1/plans/{planID}/revisions
POST   /api/v1/provisioning-profile-revisions/{revisionID}/retire
GET    /api/v1/provisioning-profiles
POST   /api/v1/provisioning-profiles
GET    /api/v1/provisioning-profiles/{profileID}
GET    /api/v1/provisioning-profiles/{profileID}/draft
PATCH  /api/v1/provisioning-profiles/{profileID}/draft
POST   /api/v1/provisioning-profiles/{profileID}/publish
GET    /api/v1/provisioning-profiles/{profileID}/revisions
GET    /api/v1/queue/events
GET    /api/v1/reverse-dns/requests
POST   /api/v1/reverse-dns/requests/{requestID}/reviews
POST   /api/v1/reverse-dns/requests/{requestID}/retry
GET    /api/v1/reverse-dns-providers
POST   /api/v1/reverse-dns-providers
GET    /api/v1/server-batches/reinstall-images
POST   /api/v1/server-batches/{action}
DELETE /api/v1/server-delegations/{delegationID}
GET    /api/v1/server-notices
GET    /api/v1/servers
POST   /api/v1/servers
POST   /api/v1/servers/preallocations
GET    /api/v1/servers/{serverID}/audit
GET    /api/v1/servers/{serverID}/hardware-changes
DELETE /api/v1/servers/{serverID}/hardware-changes/{changeID}
GET    /api/v1/servers/{serverID}/backup-plan
PUT    /api/v1/servers/{serverID}/backup-plan
PATCH  /api/v1/servers/{serverID}/native-config-tracking
GET    /api/v1/servers/{serverID}/native-config-state
GET    /api/v1/servers/{serverID}/native-config-rollout-plan
POST   /api/v1/servers/{serverID}/native-config-rollouts
POST   /api/v1/servers/{serverID}/normalization-plans
GET    /api/v1/servers/{serverID}/normalization-plans/{planID}
POST   /api/v1/servers/{serverID}/normalization-plans/{planID}/execution
GET    /api/v1/servers/{serverID}/configuration
GET    /api/v1/servers/{serverID}/addresses
POST   /api/v1/servers/{serverID}/configuration-plans
POST   /api/v1/servers/{serverID}/configuration-changes
POST   /api/v1/servers/{serverID}/console-tickets
POST   /api/v1/servers/{serverID}/serial-console-tickets
GET    /api/v1/servers/{serverID}/remote-console
GET    /api/v1/servers/{serverID}/metrics
POST   /api/v1/servers/{serverID}/migration-completions
POST   /api/v1/servers/{serverID}/password-resets
POST   /api/v1/servers/{serverID}/credential-reveals
POST   /api/v1/servers/{serverID}/rebinds
POST   /api/v1/servers/{serverID}/actions/{action}
GET    /api/v1/servers/{serverID}/reverse-dns
POST   /api/v1/servers/{serverID}/reverse-dns
GET    /api/v1/servers/{serverID}/backup-repositories
GET    /api/v1/servers/{serverID}/backup-schedule
PUT    /api/v1/servers/{serverID}/backup-schedule
GET    /api/v1/servers/{serverID}/media
GET    /api/v1/servers/{serverID}/media-options
GET    /api/v1/servers/{serverID}/reinstall-images
GET    /api/v1/servers/{serverID}/install-images
POST   /api/v1/servers/{serverID}/actions/install
DELETE /api/v1/servers/{serverID}/preallocation
GET    /api/v1/servers/{serverID}/ssh-key-options
GET    /api/v1/servers/{serverID}/rescue-images
POST   /api/v1/servers/{serverID}/media-mounts
POST   /api/v1/servers/{serverID}/media/{assignmentID}/eject
GET    /api/v1/servers/{serverID}/network-options
PUT    /api/v1/servers/{serverID}/destructive-lock
GET    /api/v1/servers/{serverID}/pve-lock
POST   /api/v1/servers/{serverID}/unlock
PATCH  /api/v1/servers/{serverID}/administrative-state
GET    /api/v1/servers/{serverID}/storage-options
GET    /api/v1/servers/{serverID}
GET    /api/v1/servers/{serverID}/plan-change-options
POST   /api/v1/servers/{serverID}/assignment-changes
POST   /api/v1/servers/{serverID}/plan-changes
GET    /api/v1/servers/{serverID}/backups
POST   /api/v1/servers/{serverID}/backups
DELETE /api/v1/servers/{serverID}/backups/{backupID}
GET    /api/v1/servers/{serverID}/backups/{backupID}/restore-plan
POST   /api/v1/servers/{serverID}/backups/{backupID}/restore
GET    /api/v1/servers/{serverID}/network-interfaces
GET    /api/v1/servers/{serverID}/network-interfaces/{nicID}/addresses
GET    /api/v1/servers/{serverID}/network-interfaces/{nicID}/tenant-firewall
PUT    /api/v1/servers/{serverID}/network-interfaces/{nicID}/tenant-firewall
GET    /api/v1/servers/{serverID}/network-interfaces/{nicID}/firewall-status
POST   /api/v1/servers/{serverID}/network-interfaces
PATCH  /api/v1/servers/{serverID}/network-interfaces/{nicID}
POST   /api/v1/servers/{serverID}/network-interfaces/{nicID}/address-reassignments
DELETE /api/v1/servers/{serverID}/network-interfaces/{nicID}/addresses/{assignmentID}
DELETE /api/v1/servers/{serverID}/network-interfaces/{nicID}/ipv4-blocks/{allocationID}
DELETE /api/v1/servers/{serverID}/network-interfaces/{nicID}
GET    /api/v1/servers/{serverID}/volumes
POST   /api/v1/servers/{serverID}/volumes
POST   /api/v1/servers/{serverID}/volumes/{volumeID}/growths
POST   /api/v1/servers/{serverID}/volumes/{volumeID}/attachments
DELETE /api/v1/servers/{serverID}/volumes/{volumeID}/attachment
DELETE /api/v1/servers/{serverID}/volumes/{volumeID}
GET    /api/v1/storage-locations
POST   /api/v1/storage-locations
GET    /api/v1/storage-pools
GET    /api/v1/system/audit
POST   /api/v1/system/credential-key/rotations
POST   /api/v1/system/release-trust/rotations
GET    /api/v1/system/update
POST   /api/v1/system/update
POST   /api/v1/system/update/recover
POST   /api/v1/system/update/nodes/{hostID}/retry
GET    /api/v1/system/settings
GET    /api/v1/system/status
GET    /api/v1/system/appearance
GET    /api/v1/system/appearance/{asset}
PATCH  /api/v1/system/settings/{key}
PATCH  /api/v1/system/virtualization-settings
GET    /api/v1/usage/cycles
GET    /api/v1/usage/hosts
GET    /api/v1/usage/cycles/{cycleID}
GET    /api/v1/usage/cycles/{cycleID}/export
GET    /api/v1/usage/cycles/{cycleID}/evidence
GET    /api/v1/usage/cycles/{cycleID}/evidence/export
GET    /api/v1/users
POST   /api/v1/users
POST   /api/v1/users/batch/lifecycle
GET    /api/v1/users/{userID}
GET    /api/v1/users/{userID}/groups
PATCH  /api/v1/users/{userID}
POST   /api/v1/users/{userID}/password-reset
GET    /api/v1/users/{userID}/mfa
POST   /api/v1/users/{userID}/mfa/recovery-codes
POST   /api/v1/users/{userID}/role
POST   /api/v1/users/{userID}/lifecycle
GET    /api/v1/users/{userID}/notifications
PUT    /api/v1/users/{userID}/notifications
```

</details>
<!-- http-wire-contract:end -->

后端原始响应、命令输出、文件路径和 secret 不进入公开错误。`provider_rejected` 是
Operation phase，不是 HTTP error code。
已知唯一性/区间冲突返回 `409 conflict`，无效关联返回 `400 validation_failed`；数据库内部 CHECK、NOT NULL 或未知资源不足错误返回 `500 internal_error`，不伪装成用户输入错误。只有明确的 Host/bridge NIC 容量约束映射为 `capacity_exceeded`。服务端保留 SQLSTATE、约束名和原始错误链用于诊断，不向客户端暴露数据库内容。

## 认证与写请求

浏览器使用 `__Host-virtoka_session` 会话 Cookie。Cookie 写请求校验 Origin，并将
`__Host-virtoka_csrf` 的值通过 `X-CSRF-Token` 提交。用户门户通过 `X-Virtoka-Portal: user`
将登录账户的业务权限收窄至本人。API token 使用 `virtoka_` 前缀和 Bearer authentication，
并受 role、scope、Owner boundary、有效期和撤销状态约束。

认证后的业务写接口没有统一请求频率上限。登录、MFA、API token 管理、Node 配对和
Console 等敏感入口按各自的滥用边界返回 HTTP 429 和 `rate_limited`。批量 Server 动作
每个请求最多包含 50 台 Server。

创建 command、Operation 或持久化变更的接口不要求客户端提供请求键。每次未带键的提交独立受理，返回本次任务或结果；已有任务占用实例时按原权限、状态和资源锁拒绝冲突请求。鉴权、CSRF、revision 和资源归属检查保持不变。

API 集成可选择显式使用以下兼容头，以重放同一次提交：

```text
Idempotency-Key: <bounded opaque value>
```

幂等域包含 principal、HTTP method、资源 scope 和 key；同一 key 只能重放同一输入。
SMTP 设置的密码参与输入摘要，但不进入收据正文或审计。修正前已保存的、包含非空密码的 SMTP
收据不含密码信息；修正后重放这些旧键可能返回 `conflict`。调用方应先读取当前设置、确认原请求结果，
确需新修改时使用新键。VM 重装的密码重放规则见下文，不采用 SMTP 设置的比较规则。
显式使用 key 时，重试沿用原 key，新操作使用新 key。管理端在同一次批量实例确认内为各实例保留稳定的 `idempotency_key`。客户端不会自动重发写请求。超时后先查询任务。
批量宿主机开关提交 `host_ids`，重复提交同一目标值不会重复产生审计变更。
两类批量接口每次最多处理 50 个互不重复的资源。

使用 API token 直接调用已开放的操作不要求二次确认、确认文本、风险确认字段、近期浏览器认证或逐次人工批准。调用方在编写集成时负责理解风险；所有既有 token 在原有角色、scope 和资源权限范围内直接适用，不新增危险动作授权。浏览器高风险操作仍要求近期认证和既有交互确认。Revision/digest、Binding generation、资源锁和恢复证据仍是实际操作条件。

## 服务通知、计划维护与实例行政状态

`PUT /api/v1/servers/{serverID}/destructive-lock` 返回 `server,reused`。客户收到与实例列表相同的 `server` 字段，管理端收到完整实例状态。

维护 `action` 为 `update/publish/start/complete/cancel`。请求、授权、分页、版本和邮件受众契约见 [计划维护](maintenance.md)。
通用通知支持 `kind=maintenance|general|abuse` 和 `read_policy=remember|always`；输入省略时分别为 maintenance、remember，保存、响应和历史版本均包含明确值。一般通知和 abuse 无预计时间，发布后可直接 `complete`；`start` 仅适用于维护。单对象响应为 `notice,reused`（GET 无 reused）。`inbox` 只返回当前账户拥有的实例关联的活动通知，每条去重且不含其他用户或基础设施范围；`server-notices` 逐台检查现有实例读取权限。完整契约见 [服务通知](notices.md)。
`administrative-state` 要求 administrator/operator 与 `servers:write`，接受 `{"state":"enabled|held"}`，可选携带 `Idempotency-Key`；响应为 `server,reused`。它只改变平台写入授权，不执行关机，不结束用量周期，不撤销已有 Operation。`suspend`/`unsuspend` 是独立生命周期动作，仅管理员或操作员可执行，分别暂停/恢复 PVE QEMU 或 Native Guest；LXC 不提供此能力。`server.suspended` 随后端已保存的暂停策略读回，不覆盖 `held`；电源结果仍独立核对。暂停策略阻止 Host 重启后的自动开机，恢复时还原原 onboot 设置。恢复已关机的实例保持关机。已删除实例不能变更状态。

`held` 是单实例的 Panel 维护冻结，阻止新的普通业务自动任务和危险请求；Node 已授权的本地策略、
onboot 和救援到期收尾继续执行。响应成功表示 Panel 状态已生效，不表示 Guest、Node 或宿主机被冻结。
它与 Host `maintenance`、平台更新维护模式及计划维护公告分别独立。
手动进入/退出救援在受理事务内复核实例仍为 active、enabled 且未 suspended；先于冻结受理的
请求仍可按同一幂等键返回原任务并继续执行。Node 救援到期与 Panel 对其结果的收尾保持原规则。

外部集成的权限与生命周期约定见 [API 自动化接入](api-automation.md)。

## Pagination

列表接受 `limit` 和 `cursor`。普通 page size 最大 200；Host inventory 和 Operation steps
有各自的更高固定上限。Cursor 是 opaque 值，客户端不得解析。

- Host、Server、User、Plan、Provisioning Profile、Catalog Image、Server Media Option 和 Storage Pool
  使用稳定 ID keyset。
- Operation、Notification、Queue Event、Usage Cycle、Backup、Audit 和 Reverse DNS Review 使用 `(timestamp, id)` 倒序 keyset，
  最新记录在前。
- Plan、Backup Plan、Provisioning Profile 和 Catalog Image 的修订列表使用不可变版本号 keyset；
  客户端仍将 cursor 视为 opaque 值。
- 时间 cursor 绑定 endpoint、Owner authorization boundary 和全部服务端过滤条件，不能跨查询复用。客户端须原样回传完整的 `next_cursor`，包括超过 256 字符的本地计划备份游标。
- `GET /api/v1/operations` 支持 `server_id`。
- `GET /api/v1/notifications` 支持 `state`、`kind` 和 `source_id`。
- `GET /api/v1/usage/cycles` 支持 `server_id` 和 `state`。
- 用量周期列表和 `GET /api/v1/usage/cycles/{cycleID}` 对客户返回当前归属范围内的用量、额度和网络限制状态。套餐修订、权益 ID、宿主机及其策略版本、配额绑定代次、计量源数量和内部错误码仅在管理端返回。管理端详情同时返回 `line_items` 和 `adjustments`。已结算周期的 `/export` 使用独立的版本化导出格式。
- `GET /api/v1/hosts` 支持 `provider_id` 和 `availability_zone_id`。
- `servers`、`hosts`、`users`、`groups`、`plans`、`backup-plans`、`catalog-images`、`provisioning-profiles`、`usage/cycles` 和 `system/audit` 列表支持 `q`。搜索去除首尾空白、不区分大小写，按字面子串匹配，在分页前执行；`%` 和 `_` 不作通配符。空搜索不限制结果。Host 列表不包含已移除 Host。
- 上述列表以及 `queue/events`、`usage/hosts`、`availability-zones`、`ip-groups` 支持逗号分隔的 `match` 稳定值。客户端将当前语言中命中的角色、状态、动作或类型标签映射为稳定值；这些匹配与原始 `q` 使用 OR 关系，仍受原权限和显式筛选约束。`q` 最多 256 字节，`match` 最多 8192 字节。审计匹配动作、资源类型和结果；镜像禁用时匹配展示状态 `disabled`；实例匹配电源状态及可见的 `stale`。宿主机状态使用与返回值相同的实时连接事实，按未连接、维护、停用、正常的优先级筛选，扫描到匹配页满或数据结束，不先截断再过滤。默认可用区使用 `availability_zone_default`。宿主机用量完整性仍复用原有 gap、source、baseline 和 rejection 判据。改变搜索条件（包括 `match`）后从第一页查询。
- 搜索字段限于该角色可见的名称、标识和状态。用户实例搜索匹配实例 ID、名称和主 IP，管理端还匹配所有者、Host 和可用区名称。时间游标同时绑定 `q`，改变搜索条件后从第一页重新查询。
- 用量周期搜索匹配实例名称、周期状态和完整性，不匹配用户响应隐藏的管理字段。计入额度的来源在本周期内异常结束、存在被拒绝的读数，或与尚未解决的计量序列缺口重叠时，完整性匹配 `incomplete`，其余匹配 `complete`。完整性同样遵循子串规则，`q=complete` 会同时命中这两个值。
- Host 列表和详情中的 `connected` 表示两分钟内存在成功的控制通道健康观测；它是运行时事实，
  不写入 Host 生命周期。`migration_transfer_ready` 仅表示内部迁移传输端点已经就绪，不暴露其地址。
- 已接入 PVE Host 的 `pve_cluster_identity` 是只读拓扑事实，不是可操作资源，也不产生 cluster URL、列表或设置项。
- `GET /api/v1/servers` 支持 `owner_id`、`provider_id`、`host_id` 和 `availability_zone_id`；过滤在 cursor pagination 之前执行。用户边界内的请求只能省略 `owner_id` 或指定自身 ID，越界过滤返回 `403 forbidden`。
- 用户 `number` 是数据库分配的唯一递增数字编号，删除后不复用；历史用户按 `created_at, id` 回填。创建、列表和详情返回该字段，列表 `q` 支持编号搜索；`id` 继续作为认证身份、URL 路径、关联键和分页游标依据。
- `POST /api/v1/users/{userID}/lifecycle` 和 `POST /api/v1/users/batch/lifecycle` 接收 `lifecycle=active|suspended|closed`，仅管理员且具有 `users:write` scope 时可操作。账号已处于目标状态时直接返回当前账号，跳过状态更新、会话/令牌撤销和变更审计。已关闭账号转为启用或暂停返回 `409 conflict`。关闭会保留账号与历史记录，仍有实例、未结算用量或拥有用户组时禁止关闭。系统始终保留至少一名启用的管理员。
- 批量接口还接收 `user_ids`（1–50 个不重复的字符串用户 ID）。状态、会话/令牌撤销、用户组状态、逐用户审计和幂等回执在同一事务提交，任一失败整批回滚。成功返回 `users,reused`。浏览器当前账号禁止通过批量操作停用或关闭。
- 实例 `server.number` 是数据库分配的唯一递增数字编号，删除后不复用；历史实例按 `created_at, id` 回填。`server.id` 继续作为业务身份、URL 参数和分页游标，搜索同时匹配数字编号。
- 管理端实例列表的 `allocation` 展示当前 Binding 的配置观测（`vcpus`、`memory_bytes`）和有效系统盘/数据盘分配容量（`disk_bytes`，含分离卷，不含待扩容增量）；缺失字段表示尚无数据。`bandwidth.ingress_bps` / `egress_bps` 为活动网卡设定平均速率上限的合计，单位 bits/s；任一网卡该方向不限速时合计为 `0`。这些字段不是实时资源使用率。
- 实例详情的 `product_configuration` 提供上次已确认的 `vcpus` 和 `memory_bytes`。待安装或尚无资源观测时省略。
- 管理端列表 `traffic` 为计量就绪实例的当前开放周期，包含 `ends_at`、`counted_bytes` 和 `included_bytes`。额度 `0` 表示不限流量；计量未就绪或没有当前周期时省略。产品列表不暴露此管理投影，保持原有用量权限边界。
- `GET /api/v1/options/profile-revisions` 支持 `provider_id`，并可在互斥的 `availability_zone_id` / `host_id`
  中选择一个交付边界。只返回至少有一台已启用、非维护中的 Host 能同时满足存储、CPU、网络、可用区地址池和镜像要求的修订。指定 Host 时仅检查该 Host。

## Health 与认证路由

`live` 只证明进程可服务。`ready` 使用业务写入和任务调度共用的检查，要求运行时启动完成（含 PostgreSQL schema 校验）、平台模式为 ready、平台凭据密钥版本与当前 keyring 一致、控制器健康且没有进行中的更新事务。数据库容量、连接统计和 TimescaleDB 维护统计由系统设置接口提供。
API token 明文只在创建响应中返回一次，服务端保存 domain-separated hash。
同一账户未撤销的 API token 名称不可重复。撤销后可使用原名称创建新 token；旧 token 及其审计记录保留，旧凭据不会恢复有效。
`GET /api/v1/auth/profile` 的 `token_scopes` 列出当前入口的账户角色可签发的 API token scope。管理员和操作员可签发 `providers:write`。调用端点时仍需满足该端点的角色和资源权限。

`GET /api/v1/dashboard` 返回精确聚合值，不从任何分页列表推断总量。用户边界额外返回
`current_usage_cycles`，以及十进制 JSON string 形式的 `current_ingress_bytes`、
`current_egress_bytes`、`current_counted_bytes` 和 `current_included_bytes`；聚合范围是当前
Owner/Delegation 可见、Plan 允许查看、当前时刻位于有效区间内且尚未 finalized 的 Usage Cycle。任一当前套餐不限流量时，
`current_included_bytes` 为 `"0"`。

浏览器登录签发固定两小时的会话票据，Cookie 不设置持久过期时间。`POST /api/v1/auth/session`
使用当前会话显式续签并替换票据，重新开始两小时有效期；普通 API 请求不延长票据。Web 客户端每
15 分钟续签一次，因此至少一个页面保持运行时，同一浏览器的新标签页可复用持续续签的会话。
凭据无效或已撤销返回 401 并清除会话 Cookie；认证存储等基础设施故障返回 5xx，保留现有 Cookie。
`POST /api/v1/auth/session/verify` 需要当前浏览器会话和 CSRF，提交 `password` 与可选的
`second_factor`；已启用 MFA 的账户必须提供动态代码或恢复代码。验证复用登录限流，成功后只更新当前
会话的认证时间，返回 204，不自动重试原操作。

模拟登录使用管理员的浏览器会话。标签页只在 `sessionStorage` 保存目标用户 ID，在请求中发送
`X-Virtoka-Impersonate-User: <user_id>`。每次请求都要求会话所有者是有效管理员，目标是有效普通用户。
模拟身份只有目标用户的权限，不能使用 API 令牌模拟登录。无效目标或无权模拟时返回 401，保留主会话 Cookie。

所有标签页共用管理员的认证时间和会话有效期。管理端打开模拟页时，`POST /api/v1/auth/session/impersonate`
使用目标用户请求头和 CSRF，记录进入审计并返回当前身份，不签发凭据。刷新时 `GET /api/v1/auth/session` 只读取身份。
模拟页的 `POST /api/v1/auth/logout` 记录退出审计，由浏览器清除本页目标。主会话退出、撤销或过期后，
所有模拟身份失效。模拟操作的审计 `actor` 为管理员，`impersonated_user_id` 为目标用户。

内置控制台握手提供 `binary` 和 `virtoka.impersonate-user.<user_id>`，服务端只协商 `binary`。
一次性票据绑定管理员会话和目标用户。连接期间持续复核双方的账号状态和目标用户的实例权限。

管理员或运维员尚未配置 MFA 时，密码校验成功的登录请求返回
`mfa_choice_required`，不创建会话。客户端可以进入 MFA 配置，或在重复确认后以
`without_mfa_confirmed=true` 重新提交当前登录。该字段只允许没有 MFA 凭据的账户继续，不能绕过已经启用的 MFA。
MFA enrollment confirm 默认生成恢复码；显式提交 `generate_recovery_codes=false` 时只启用 TOTP，不创建恢复码。
MFA enrollment 响应包含本地生成的 `qr_code` PNG data URL、`uri` 和供手动输入的 `secret`；它们均包含密钥材料。

SSH 公钥管理只接受浏览器用户会话。每个用户最多保留 10 个有名称的 active OpenSSH 公钥；服务端解析并
规范化公钥、去除 comment，并按名称和 fingerprint 防止重复。删除只影响以后创建或重装时的选择，已经
进入 Operation 的公钥快照不变。

## Group 协作授权

`GET /api/v1/groups/{groupID}` 返回 `group` 以及调用账号当前有效的可选 `membership`；管理端读取自己未加入的组时省略 `membership`。权限判断不依赖 membership 分页是否已经加载。`GET /api/v1/groups/{groupID}/delegations` 的每项在授权事实之外直接返回 `server_name`、`grantor_name` 和 `grantee_name`，客户端不再借用实例或成员分页拼接委派身份。

该列表可按 `server_id` 筛选，筛选发生在 cursor pagination 之前。客户的实例列表和详情均通过 `access` 标明直接所有权或委派来源。指定自己的 `owner_id` 时仅列出自己拥有的实例。

更新实例委托时，受委托成员不存在、所属组不匹配或账号不活跃返回 `conflict`；数据库读取失败按服务错误处理，不作为成员状态冲突，失败不替换原有委托。

Group role 只管理成员关系；它不会授予 Server action。只有当前 Server Owner 可以把自己拥有的
Server 委派给同组的 current Membership，并逐项声明 action。委派不会改变 Owner、套餐、账单或
Usage 归属，也不能由接收者再次转授。Membership/Delegation generation、Owner assignment 和 Group
lifecycle 在每次请求时重新校验。

最后一名可用 Owner 被 suspend 时，Group 在同一事务内进入 `owner_unavailable`。此时暂停邀请的创建、响应与撤销，以及角色和委派变更。已有委派继续按其 action set 生效。平台管理员只能从当前有效的 active Membership 中恢复 Owner。关闭 Group 仍要求用户先完成 Owner 移交。

邀请仅支持已注册的 active 用户。系统按邮箱查找账号，未注册邮箱返回 HTTP 400 / validation_failed。邀请绑定稳定的 UserID，不使用可转发 token，更换邮箱不改变邀请归属。领取投递任务时会重新检查邀请状态、有效期和收件账号。邀请已失效或收件邮箱已变化时，旧投递标记为 `superseded`。

邀请响应的 `membership` 在接受成功时为成员关系对象，拒绝或邀请已过期时为 `null`。
到期后，管理端邀请记录显示 `expired`，被邀请人的待处理列表不再显示该邀请。撤销已过期的邀请返回 `409 conflict`。

## Host 与 Enrollment

Meter 审计事件处理接口 `POST /api/v1/hosts/{hostID}/meter/integrity-events/{eventID}/resolve`
仅允许具有 `usage:write` scope 的 administrator，接受可选 `Idempotency-Key` 和必需的 JSON
`{"reason":"核对证据后的处理原因"}`。原因必须为非空单行文本，最多 512 字节。
事件 ID 来自 Host Meter 状态的 `integrity_events`。成功返回 `200 {event, reused}`，
并记录 `meter.audit.resolve` 审计；同一幂等键重试返回原结果。不存在或不属于该 Host 的事件返回
`404`；已处理、非当前 installation 或非 `node_panel_ledger_mismatch` 事件返回 `409`。
此操作是管理员接受历史不确定性的明确决策，不声称旧记录已经修复；历史故障区间和用量记录保留，
受影响周期仍须通过已有 adjustment/resolve 流程处理。Node 上报的数据丢失事件只能由 Node 恢复事实关闭。

`POST /api/v1/hosts/{hostID}/refresh` 接受可选字段 `meter_audit`。设为 `true` 时先核对该 Host 最多 32 条已入账记录，再刷新 Host。沿用 `hosts:write` 权限。无已入账记录或核对范围超出保留窗时返回 404。记录不一致时返回 409 `conflict`，并登记完整性事件。

`resource-options` 是单个 Node 当前资源快照，不使用普通 200 条 page 上限；其存储和观测网络数量分别受
Node inventory wire contract 的 512/1024 上限约束。业务网络绑定使用 `networks[].target` 的 `bridge_name` 和 `revision`，提交时核对该网桥及其当前观测版本。桥接和路由网络使用已启用的网桥，VLAN 中继要求网桥启用 VLAN 感知。路由拓扑仅适用于 Native，交付实例时要求网桥配置为随宿主机启动。
关联网络可用 `GET /api/v1/networks?host_id={hostID}` 查询目标宿主机范围内的 active Network。PVE 结果包含同一已观测集群中其他节点的网络。列表条目包含 `provider_name`，可通过查询参数 `provider_id` 进一步筛选。
已映射业务网络或已有实例网卡占用的网桥，不能删除或关闭自启动。关闭 VLAN 感知也会检查现有 VLAN 映射与网卡放置。保存或应用遇到此冲突时返回 `409 host_interface_in_use`。网桥配置应用期间暂停新的绑定和放置，成功后由节点重新探测受影响的网桥。
存储的 `capacity_bytes`、`used_bytes` 和 `available_bytes` 分别来自库存观测。文件系统保留空间可能使已用与可用之和小于总容量。

`POST /api/v1/hosts/{hostID}/enrollment/install` 的接入前置条件冲突返回 HTTP 409、`code=conflict`。
`message` 区分 `manual pairing is active for this Host`（手动配对未结束）、`Host is already enrolled`（已接入）、
`Host has been removed`（已移除）和 `Host SSH key is not confirmed`（SSH 指纹未确认）。
接入目标的 Native machine-id 或 PVE 集群节点已由其他未移除 Host 管理时，返回
`409 conflict`、`message=target machine is already managed`；移除旧 Host 后可重新接入。

Host `network-configuration` 保存、放弃和应用按调用者、路径、幂等键及规范化输入重放。
成功后的重放不重新检查接口名称是否已存在或组件当前版本；同键修改输入仍返回冲突，
新请求仍检查当前 Host 可写性、组件版本和拓扑依赖。

`GET /api/v1/hosts/{hostID}/virtualization` 返回对应节点驱动的已探测能力，并在已有 Node
容量观测时附带 `capacity`（物理 vCPU、物理内存及观测时间）。节点检测到有效的 ZFS ARC
内核统计时，`capacity.zfs_arc` 额外返回当前 `size_bytes` 和运行时 `max_bytes`；未检测到时省略。
未收到容量观测时省略 `capacity`，不伪造数值。PVE 投影的 `cpu_model` 来自当前节点状态中的物理处理器型号，
不使用主机架构或虚拟机 CPU type 代替。

`GET /api/v1/hosts/{hostID}/health` 在节点支持时返回 `load_average`，分别包含 Linux
1、5、15 分钟系统负载；节点尚未上报时省略该字段。

`GET /api/v1/hosts/settings` 使用 `hosts:read` 权限，只返回 `ksm_enabled`、
`virtualization_defaults` 与 `traffic_policy_defaults`；它供宿主机页面解析宿主机设置的全局来源，
不暴露平台状态或其它系统设置。

`POST /api/v1/hosts/{hostID}/remove` 要求管理员权限；API token 还需 `hosts:write` scope。
浏览器使用有效登录会话，管理界面在提交前通过弹窗确认目标宿主机。
请求体为 `{}` 或 `{"confirm_offline":true}`。离线节点未经二次确认时返回
`409 host_offline_confirmation_required`；确认后撤销 Panel 管理授权并移除宿主机。
重复移除同一宿主机时，继续尚未完成的移除任务，不创建第二个任务。

`removal-blockers` 返回实例占用（`server_bindings`）、待安装实例（`pending_installations`）与已派发且尚未结束的 Node 任务（`operations`），每类包含 `count` 和最多 20 个稳定资源 ID。待安装实例必须先取消；派发结果未知或仍在执行的任务必须先完成或处理，移除事务会再次检查；未派发任务不因此阻止移除。
关机实例、创建或迁移中的目标预留，以及尚未清理的迁移源实例均算占用。
有实例占用时，移除请求返回 `409 conflict`、`message=Host still has instances`。
IP、网桥映射、镜像、备份、计量记录和接管候选不单独阻塞移除。

`PATCH /api/v1/hosts/{hostID}/maintenance` 接受 `{"maintenance":true|false}`。维护模式不改变
Host lifecycle；监控、计量、控制通道和版本维护继续运行，新 placement 与业务写入被拒绝。
待接入 Host 可直接移除；该操作在 Panel 本地关闭配对、吊销临时身份并删除接入草稿，不联系 Node。
已接入 Host 无实例占用即可移除，无需手动开启维护模式；受理时自动冻结新部署并终止其他 Host 任务。
同一调用者在幂等记录有效期内重放相同移除请求，返回原任务；成功移除后不因 Host 已移除而拒绝，
也不重复撤销身份或创建删除任务。新请求仍检查当前权限及移除条件。
移除事务释放无实例归属的 IP 和网段分配，同时退役存储位置，以及当前版本位于该 Host 的仓库；不删除磁盘文件、目录或备份。
当前网桥映射随 Host 移除，所属 Source 的网络同时退役，网络和地址段历史保留。部署配置引用不视为资源占用。
仓库历史版本和备份记录保留，不阻止移除。
仓库退役禁止受理新备份；其他 Host 上已受理的备份继续使用固定版本，历史备份仍使用原 revision、
凭据和执行 Host 进行恢复、删除与校验。

AvailabilityZone 是扁平的计算、实例和 IP 组归属边界。平台初始化时创建唯一的默认可用区；
`number` 是数据库分配的唯一递增数字编号，重命名不变且不复用；历史可用区按默认区优先、`created_at, id` 回填。`id` 继续作为业务身份、URL 参数和分页游标，搜索同时匹配数字编号。
`ipv4_group_count` 和 `ipv6_group_count` 分别统计活跃网络下未删除的 IPv4 和 IPv6 网段（含委派池），与 IP 组列表的地址族范围一致。
`POST /availability-zones` 创建普通可用区，`PATCH /availability-zones/{zoneID}` 只允许重命名非默认可用区。
`PATCH /hosts/{hostID}/availability-zone` 使用 `{"availability_zone_id":"..."}`，在同一事务移动 Host 与当前实际
放置在该 Host 上的 Server。Server 始终跟随当前 Host；迁移或 rebind 切换 Binding 时同步更新。创建 Server
必须归入一个可用区；管理界面显式提交
`availability_zone_id`，未提交的 API 请求归入默认可用区。

`PATCH /hosts/{hostID}/enabled` 接受 `{"enabled":true|false}`。禁用只禁止该 Host 成为新建 Server
或迁移的新目标，不冻结现有 Server 的开关机、重启、重装和迁出；维护模式仍负责冻结业务操作。
`POST /host-batches/{action}` 支持 `enable`、`disable`、`enter-maintenance` 和
`exit-maintenance`，请求体为 `{"host_ids":[...]}`，每次 1 到 50 台 Host，逐项返回结果。

Host 是公开的一等计算资源。`POST /api/v1/hosts` 接受 `name`、`ssh_address`、`ssh_port`、
`provider_profile` 和 `availability_zone_id`。`provider_profile` 必填，接受 `pve`、`native_qemu`、
`virtfusion`。服务端在同一事务创建内部一对一 Source，
客户端不提交或管理 Source ID。公开 API 不提供
Provider/Source CRUD，也不把 PVE cluster 建模为资源。SSH 地址和端口必须同时提供或同时省略；省略时
Host 只能通过手动安装包主动出站接入。SSH 仍是默认接入方式。

`PATCH /api/v1/hosts/{hostID}` 接受 `{"name":"..."}`，只修改 Panel 显示名称，不改变 PVE node、
Native Host identity 或 Provider 归属。已接入 PVE Host 的列表投影通过 `pve_node_name` 返回探测到的
节点身份，节点发现和去重不得使用可编辑显示名称。

`PATCH /api/v1/hosts/{hostID}/management-endpoint` 接受 `ssh_address` 和 `ssh_port`。待接入 Host
直接替换目标并清除本次接入产生的 SSH 信任和临时身份；已接入 Host 只有在新目标呈现原有固定
SSH host key 时才切换。主动出站接入且尚未固定 SSH host key 的 Host 在首次设置管理地址时固定探测到的 key。

`PATCH /api/v1/hosts/{hostID}/enrollment` 接受 `provider_profile`、`ssh_address`、`ssh_port`，
供持有 `hosts:write` 的管理员或操作员修改尚未安装的待接入 Host。类型和地址在同一事务更新，保留 Host、Source 和可用区身份；
任何修改均清除 SSH 信任并撤销临时身份，必须重新探测与确认指纹。已接入、已生成安装身份、正在手动配对或 Source 已使用时返回 `409 conflict`。
修改与 SSH 安装串行执行，不能改变已受理安装的目标或类型。

PVE Host 不保存或接受 PVE API token。默认流程由 Panel 通过已确认 SSH host key 完成 Node bootstrap，运行期由
Node 在本机调用固定、类型化的 `pvesh --noproxy` 路径。`virtualization` 的 PVE 投影包含当前节点和
本地发现的节点名称/在线状态，仅用于生成其它待接入 Host；每台 Host 仍需独立 probe、确认 fingerprint
并提交一次性 SSH 凭据，或由管理员显式选择手动安装与短时配对。

`POST /api/v1/hosts/{hostID}/enrollment/install` 请求体接受二选一的 `password`/`private_key`，以及非 secret 的可选布尔值 `allow_experimental_arm64`。检测到 Native/ARM64 时该值必须为 `true`；未授权返回 `capability_missing`。PVE/ARM64 与 PVE/AMD64 都使用稳定支持层级，实际能力仍由 Enrollment 后的 PVE API probe 决定；服务端根据 profile 与远端 `uname` 选择 installer tier，客户端不能直接提交 tier。

Native Host 的虚拟化能力中，`machines[].host_model` 为 true 表示该机型支持 libvirt 的 `host-model`。
迁移可使用目标 Host 已报告的同版本 i440fx，创建实例的机型选项保持不变。

Host 响应中的 `repository_support` 是当前 Node 对外部仓库客户端的实时能力事实：
`object_drivers` 只包含该 Host 可执行的远端 ObjectEndpoint 协议，`pbs` 表示固定
`proxmox-backup-client` 是否可用。Server 的可选仓库列表按当前
Host 过滤；操作提交时再次校验，缺少客户端时在进入 Node 前返回冲突，不能回落到 Panel 中转或
其它协议。`local_mount` 仍由 StorageLocation 与 Host ownership 校验，不属于该列表。

Enrollment 先 probe，再由管理员带外核对 fingerprint 并 confirm。Install 请求中的 `password`
和 Ed25519 `private_key` 必须二选一；它们只存在于当前请求内存，不进入数据库、Operation、Audit
或日志。`control-identity-repairs` 使用相同的一次性凭据边界，但只通过固定 host key 修复既有 Node
control identity。

手动接入只用于 Node 能主动访问 Panel、但 Panel 不能通过 SSH 入站连接 Host 的情况。
`manual-package` 与待接入 Host 的 `pairing` POST 接受 `architecture`，Native/ARM64 还要求
`allow_experimental_arm64=true`。安装包是当前签名 release 的 Host 专属 gzip archive，不包含配对码、
控制私钥或 SSH maintenance key；下载包不会自动开启配对。`POST .../pairing` 返回一次
`code`、`expires_at`、`purpose`、架构和 release 身份；`GET` 只返回仍打开的窗口且永不再次返回 code，
配对成功后或无活动窗口时返回 `{"pairing":null}`。窗口固定 5 分钟，整个 Panel 同时只允许一个，Panel 重启、取消或
到期都会关闭窗口并吊销尚未激活的 pending 证书。

`PUT /api/v1/node-pairing/identity` 和 `completion` 是签名安装器/Node 使用的无浏览器会话端点。
平时、code 错误、窗口过期、Panel 未 ready 或达到端点限速时统一返回 404；不通过重定向传递 code。
Node 在本机生成 Ed25519 key 和 CSR，Panel 只返回公开证书。`completion` 只有在 exact HostID、
installation ID、profile、release、证书指纹以及主动建立的 mTLS control lane 均验证成功后才提交
Enrollment 或 control identity repair。pairing client 使用 Node 操作系统 trust store；`http.origin` 的
HTTPS 证书链必须可验证，不提供跳过校验或临时信任参数。

已接入 Host 的 `POST .../pairing` 不接受安装选项，语义固定为控制证书修复，并要求 administrator、
`hosts:write`；浏览器调用还要求 10 分钟内重新认证。它是无入站 SSH 时的备用修复入口；有 SSH 的 Host 仍可使用
`control-identity-repairs`。两条路径都不升级 release、不变更 profile/installation ID/control CA，且只在
观察到 exact 新身份主动回连后切换 active certificate。

Host `network-interfaces` 返回当前观测到的接口，按接口名排序。`active` 表示接口的运行状态。
`network-mappings` 返回归属当前 Host 的业务网络映射。
`DELETE /api/v1/networks/{networkID}/host-bindings/{hostID}` 只解除指定 Host 的映射，返回 `{binding,reused}`。
administrator 或 operator 可调用，API Token 还须具备 `providers:write`，可用 `Idempotency-Key` 重试同一请求。
该网络在 Host 上存在未释放的网卡放置时返回 `409 host_interface_in_use`。
PVE 从宿主机网络配置读取已有接口；Native 从 Linux 读取全部现有接口，包括物理网卡、网桥、Bond、VLAN、
回环及其他虚拟接口，同时上报地址、成员与运行状态。网络快照首次自动采集，此后每分钟刷新，也可手动重新探测。
接口发现不依赖平台创建记录；只有网桥可作为虚拟机网络映射目标。
Host `network-configuration` 返回实际 ifupdown 配置、待应用草稿、草稿修订和应用状态。物理网卡、网桥、Bond、VLAN 均可编辑；回环与 Guest TAP 只显示运行状态。PUT 使用 `expected_revision`、`base_revision` 和单个 `change: {name, spec}` 保存草稿，省略 spec 表示删除；物理网卡不可创建或删除。保存不写宿主机文件、不创建 Operation、不重载网络。DELETE 使用 `expected_revision` 放弃整个草稿。

POST `network-configuration/apply` 使用 `expected_revision` 提交整批待修改项，返回 Operation。应用期间不能修改或放弃草稿。宿主机文件修订变化时拒绝应用，必须放弃草稿后重新编辑。Node 保留未建模的 DNS、注释和 hooks，先校验完整候选配置，再写原文件并执行 ifupdown2 重载。新的 mTLS 控制连接检查失败或重载失败时恢复原文件并重载；未确认事务在 Node 重启时恢复。回滚失败时 Operation 保持 uncertain，不自动重放。PVE 已有 interfaces.new 时拒绝覆盖其待应用修改。安装脚本为网络配置目录设置写权限，缺少 ifupdown2 时明确报告不可应用。

单个草稿最多 128 项、32 KiB，配置快照最多 1024 个可编辑接口、512 KiB；超限明确拒绝。Native 业务网络可使用已观测、持久配置为自动启动的网桥，不要求由 Panel 创建。

Native Host 的 `default-revisions` 是管理员发布的不可变安全默认值，不是运行时继承。当前只包含
不改变用户资源权益、Guest ABI、网络、QoS、备份或用量统计的内部字段。发布后仅为选择
`follow_host_safe` 的 Server 生成完整 pending `NativeConfigRevision`，不会立即修改宿主机后端。
每个 NativeConfigRevision 同时返回 `source` 与 `source_expression`：前者说明整份不可变
修订由 provision、adopt、configure、Host default 等哪条路径产生；后者只保存接管源系统能否
证明原始 inherit/省略表达式及其证据 digest。平台产生的完整修订固定为
`platform_explicit`，不会为每个字段复制一份可能漂移的来源映射。

系统设置 `ksm_enabled`、`virtualization_defaults` 与 `traffic_policy_defaults` 分别保存宿主机 KSM、
虚拟化创建和流量策略默认值。`ksm_enabled` 初始为 `true`；Host 的 `ksm.override` 为 `null` 时持续跟随
全局值，为布尔值时使用该 Host 的显式选择。Host 返回的 `ksm.enabled` 是合成后的有效值，
`ksm.revision` 用于单机修改的并发保护，`ksm.source_revision` 标识解析时采用的全局修订。
`PATCH /api/v1/hosts/{hostID}/ksm-policy` 使用 `{"expected_revision":1}` 清除单机覆盖并跟随全局，
使用 `{"expected_revision":1,"override":true|false}` 保存显式单机选择。Panel 在周期性 Host 同步中通过固定 Node RPC
按宿主机实际提供的 `ksmtuned.service` / `ksm.service` 收敛持久启停策略，并单独观测内核当前扫描状态；健康响应只保存观测事实和具体错误，
不新增安装状态机，也不因 KSM 故障把整台 Host 标成不可用。

Host 在 `virtualization_overrides` 和 `traffic_policy_overrides` 中保存显式覆盖字段；缺少的字段持续跟随
对应全局值。Host 返回的 `virtualization_defaults` 和 `traffic_policy` 是合成后的有效值。全局修改会在
同一事务内重算所有未移除 Host；若某个已接入 Host 无法支持合成后的虚拟化配置，整次全局修改被拒绝。
容量不使用全局设置或继承文档，每台 Host 直接拥有自己的 `capacity_limits`。
`PATCH /virtualization-defaults` 不修改既有 Server 或已发布 Provisioning Profile。

`PATCH /api/v1/hosts/{hostID}/settings` 原子提交宿主机设置，允许同时提供 `capacity`、`virtualization`、`ksm` 和 `timezone`。前三者分别沿用对应单项端点的 `expected_revision` 与值字段。`timezone` 使用 `{"expected":"UTC","value":"Asia/Hong_Kong"}`，值为 IANA 时区。各项版本与时区预期值全部通过才保存，冲突不保存任何项。Host 的 `guest_timezone` 是 Linux 与 Windows QEMU 安装、重装和 PVE LXC 安装的默认时区。已有和新 Host 默认 `UTC`。单项端点继续可用。
`PATCH /traffic-policy` 在有效值变化时发布新的 Host 流量策略修订；已打开 Usage Cycle 保留原快照，
新策略从后续周期生效。Native Host 创建时仍生成第 1 个内部 `default-revisions` 修订，供完整配置修订链使用。

Host 的 `capacity_limits` 包含 `vcpus`、`memory_bytes` 和 `storage_bytes`，新 Host 三项都默认为 `0`。
三项都是该 Host 上所有未释放资源预留的绝对总量上限，`0` 表示该项不设置平台调度上限。
`PATCH /api/v1/hosts/{hostID}/capacity-policy` 接受完整值：
`{"expected_revision":1,"limits":{"vcpus":128,"memory_bytes":"274877906944","storage_bytes":"4398046511104"}}`。
物理 vCPU 和内存来自 Node 容量观测。PVE 存储容量直接来自当前 active、enabled 且声明
`images`/`rootdir` content 的存储；平台自动维护其稳定 `StoragePool` 引用。Native 只使用管理员确认的
`StorageLocation` 根目录。多个目标逐项显示各自容量，调度逐目标检查实际余量；Host 总量上限不替代存储余量。

Native Host 的 `native.cpu_model` 是从宿主机 `/proc/cpuinfo` 的 `model name` 采集的真实 CPU 型号，
未取得时为空字符串，界面显示 `-`。`native.host_cpu` 只描述 libvirt CPU 能力，用于迁移兼容性判断。

`virtualization_defaults.schema_version = 2` 只有一份 Provider 无关的 `qemu`：CPU model、machine family、
autostart、Guest Agent、memory balloon、system-disk bus/cache/I/O/discard/SSD emulation/I/O thread 和 VirtIO queues。
PVE 与 libvirt Node driver 把同一份值翻译成各自调用，并按 Host capability 缩窄可选值；公开 UI 和
Profile 不把 Node driver 当作两种虚拟机。默认系统盘使用 VirtIO SCSI、`cache=none`、`aio=io_uring`、
Discard、SSD emulation 与 I/O thread。PVE 使用 VirtIO SCSI single；Native 使用一个显式 VirtIO SCSI
controller，并把该 VM 的 system/data disk 绑定到同一个 domain IOThread。Cloud-Init seed 不进入该
controller。Profile 顶层 `system_disk_qos` 是 Provider 无关的系统盘交付契约：PVE 编译为
`bps_rd/bps_wr/iops_rd/iops_wr`，Native 编译为 libvirt `iotune`，写后都必须读回精确值。PVE 的带宽值
要求 128 KiB/s 对齐，以适配其持久化的 0.001 MiB/s 精度。不支持的 Host、存储或字段组合必须在
Profile 创建前显式修正，服务端拒绝而不降级或改写。
LXC 仍使用独立的 `lxc.on_boot`，因为容器不是 QEMU。
镜像格式和存储能力属于 Host storage，CD/DVD 属于 Catalog/Plan media，console 只走面板代理。Plan
定义用量周期、流量额度和常规带宽；Host 网络策略只定义额度计入方向、预警阈值和超额动作。这些字段
不得混入 QEMU 默认值形成无效配置。

Host detail 返回生命周期、容量策略和基础运行信息；KVM、security driver、cgroup、QEMU 用户、网络与
存储等具体探测结果由对应资源接口返回。Server 管理投影返回窄 `usage_readiness` 与 reason/Meter mapping，
普通用户投影只在商业激活后可见该 Server，并始终只返回 committed 的产品资源和 `allowed_actions`。
创建或导入完成但首次计量尚未就绪时，管理员仍可读取实例及其资源观察；尚未建立的 entitlement 不视为
已满足，依赖 entitlement 的操作继续禁用。完整资源观察必须同时包含 CPU 和内存，电源指标更新保留
同一 Binding 的资源快照；尚未取得资源快照时，不推断资源已经满足套餐。
管理员 Host default、内部 QoS 和 normalization pending 不进入用户响应，但对应变更必须有 Operation/Audit。

## Server、导入、配置与控制台

`GET /api/v1/server-notices` 和 `GET /api/v1/server-batches/reinstall-images` 均通过重复的
`server_id` 查询参数传入实例集合，例如 `?server_id=a&server_id=b`；前者要求 1–200 项，
后者要求 1–50 项，逐台检查访问或重装权限。

Native/VirtFusion 接管在写入归属标记前拒绝时，任务失败并释放候选占用；候选记录为 `rejected`，
保留原观察及 Operation 引用，新的预览生成新候选。写入开始后的错误或读回不一致保持 `uncertain`，
不以“未接管”释放资源，也不自动重放接管写入。PVE 导入继续只读核对后端，不写接管标记。
PVE QEMU 导入预览在 `inspection.nics[].queues` 返回网卡显式配置的队列数，使用默认值时省略。导入后保留该配置。

VF 8 导入预览的 `observation.nics[].virtfusion_ips` 返回原地址 `address`（含前缀长度）、可选网关 `gateway`
和可选 IPv6 路由前缀 `delegation`。使用路由前缀时，`address` 是中转地址，`routed_ipv6` 是该前缀内已启用的业务地址。
无地址网卡可保留 VF 默认的 `fe80::/10` 过滤绑定，IPAM 不为此分配地址。
导入按映射的 Network 和 Host 所在可用区匹配 IPAM 地址池，
在同一事务中预留原地址和路由前缀，导入成功后激活。地址不可用、前缀或网关不匹配、网卡或地址不符合套餐时
返回 `conflict`，不会另选地址。每张网卡至多使用一个 IPv4 地址池和一个普通 IPv6 地址或中转地址。委派前缀内的业务地址单独记录。原网卡未分配的地址族保持为空。
VF 8 导入时按网卡核对默认桥接过滤和原生 VM 防火墙。在显式接管配置前，保留原 TAP 和原宿主机上的 VF 规则。
无法确认已生效的策略时返回 `virtfusion_rules_unavailable`，无法随操作保留的规则返回
`virtfusion_native_filters`。受保护网卡的规则和内核证据保存在该实例的加密恢复包中。

冷备恢复的 `restore-plan` 与 `restore` 仅供 administrator/operator 使用，普通用户和委托成员不可使用。
恢复计划返回 `destination_storages`（PVE 当前 Host 上启用且支持该 Guest 磁盘类型的存储池）。
PVE 恢复提交 `destination_storage_pool_id`：多个目标由管理员选择，单个目标由界面自动选定；
所有卷恢复到选中的存储。Native 原位恢复不接受该字段。`expected_revision`、覆盖确认和恢复后
启动选择继续有效；移除用户恢复 `confirmation_token` 分支及备份策略的 `access.restore` 字段。

系统设置 `operation_retention_days` 控制已结束任务及步骤日志，默认 30 天，范围 7–3650 天。
留存任务以 `finished_at` 计算到期时间，到期后删除步骤日志并将任务移出历史列表；详情与操作入口
返回 404。执行中、排队和 `uncertain` 任务不清理。资源关联仍需要的不可变执行记录保留，
审计日志、Panel/Node 运行日志不受该设置影响。旧的 `operation_log_retention_days` 与空日志表已删除。

`storage-options` 和 `network-options` 使用稳定资源 ID keyset pagination。Native `storage-options`
只返回当前盘点可用的存储位置。`network-options` 同时服务于添加网卡和地址重分配，返回网络标识、
名称、类型与当前可用区的候选网段。网段只包含标识、CIDR、分配模式及适用的委派长度，IP 范围和保留记录
由 IPAM 详情提供。VLAN 仅向管理端返回。只有地址重分配权限时，服务端在分页前将结果限制为该实例
当前活动网卡所在的 Network。客户网卡列表仅对允许更换 IP 的网卡返回 `nic.network_id`，用于匹配该网络的候选地址池。

Native、VF 和 PVE 导入预览与提交均按目标宿主机的网桥和 VLAN 匹配已绑定的 `public` 或 `private` 网络。
`network-options` 和 `install-resources` 也只返回这两种网络。没有地址池的网络仍可选择，网段列表为空数组。
创建实例和添加网卡时必选 `network_id`，`ipv4_prefix_id`、`ipv6_prefix_id` 可以分别省略或同时省略。
指定 `ipv6_delegation_prefix_id` 时必须同时提供 Native 路由网络上的 `ipv6_prefix_id`。
未分配地址的网卡保留设备和 MAC，不生成静态地址或默认路由，也不会因缺少地址而放宽平台防伪策略。

地址重分配只接受处于 stopped 状态的 Server。请求立即为指定地址族预留新地址，NIC ID、MAC、
设备槽位和计量源保持不变；Provider 配置及宿主机 anti-spoof/filter 精确读回后，平台才释放旧地址并
激活新租约。Native seed 或 PVE `ipconfigN` 同步更新，Guest 在下一次启动时消费新配置。结果不确定
时旧租约不会提前释放，也不会自动重放网络写入。

Provider 与 Host inventory 投影中的 `classification` 表示绑定和对账状态。存在 current Binding 时
投影直接返回 `server_id`，前端不从 Provider metadata 推测平台实例。`management_level` 只用于
Native 完整配置，值为 `canonical`、`compatible` 或 `preserved_only`；PVE 对象不返回该字段。

`options/servers` 接受最长 96 字节的 `q` 和可选 `exclude_owner_id`，在数据库过滤当前 Owner 后
最多返回 50 个非 deleted Server；它只用于管理端选择器，不替代 Server 列表 pagination。

Server 是商业资源身份；PVE VMID、guest type 和 Native domain UUID 是 current Binding 的后端
定位，不是 Server 主键。普通列表不包含未认领 inventory 或 template。

创建和导入必须固定 Owner、PlanRevision、Provider 与 placement。新建使用当前请求与 Host 默认值生成
不可变交付快照，调度和恢复时从 Operation 读取该快照。
Provisioning 或激活前失败的 Server 可以尚无 entitlement；它仍可读，但不获得 entitlement-dependent
动作。Active Server 缺少当前 entitlement 是数据契约错误。
PVE 导入在发送 Node 请求前重新读取配置；若用户确认的 digest 已变化，本次 Operation 以
`config_changed` 失败并释放未激活资源。重新预览后可提交新的导入，不会持续重试过期确认。

创建 Server 时，`GET /api/v1/options/plan-revisions?availability_zone_id=...` 返回适用于该可用区的
套餐修订及 `resources`、逐网卡 `networks` 权益。空 `availability_zone_ids` 表示全部可用区。
`GET /api/v1/options/install-resources?host_id=...&server_kind=...` 返回该 Host 的存储、绑定网络和
可用区内地址池；IPv4 地址池带 `allocation_mode`，IPv6 委派池带 `delegated_prefix_length`。
`GET /api/v1/options/install-images?host_id=...&server_kind=...&plan_revision_id=...&storage_id=...`
返回套餐允许、与 Host 的虚拟化设置兼容且可在目标存储交付的系统镜像。订阅镜像的新修订尚未缓存时，
目标存储上已验证的旧修订仍可安装。Host 默认关闭 Guest Agent 时，QEMU 实例的安装列表为空。
创建、预分配安装和重装的选项中，同名系统镜像只返回一个。仅在可用镜像中按手动导入、手动订阅、系统订阅的顺序选择。同级按套餐中的镜像顺序选择。批量重装先按镜像 ID 取交集，再按名称去重。
镜像选项用 `ssh_key_supported` 表示该目标可否使用 SSH 公钥。新创建请求包含 `name`、`owner_id`、
`plan_revision_id`、`host_id`、`server_kind`、`image_id`、`storage_pool_id` 或 `storage_location_id`、
以及按套餐网卡顺序排列的 `networks`。`ssh_key_ids` 和 `timezone` 可选。服务端重新核对全部选择，
并将实际镜像修订和交付快照固定到 Operation。服务端从 `host_id` 确定 Provider 和可用区。
创建实例和预分配时，省略或留空 `name` 会生成 `host` 加 10 位小写十六进制字符；填写时必须是有效的主机名。
后缀取创建时间（UTC RFC 3339）与平台实例 ID 拼接后的 SHA-256 摘要前 10 位。返回的 `server.name`
即实际用于安装的名称，首次安装待安装实例时沿用该值。
Linux 与 Windows QEMU、PVE LXC 均可传 IANA `timezone`。省略时在受理安装任务时固定 Host 的
`guest_timezone`。PVE LXC 接受 `UTC`、目标宿主机 `zone.tab` 中的时区及可解析为这些值的别名。
宿主机无法使用该时区时，在克隆前以 `guest_timezone_unsupported` 拒绝任务。

管理员或操作员可通过 `POST /api/v1/servers/preallocations` 创建待安装实例，请求包含 `name`、`owner_id`、
`plan_revision_id`、`host_id`、`server_kind`、对应存储 ID 和 `networks`，不含镜像。请求需要
`Idempotency-Key`，返回 `{server}`。Host 和存储须有可用镜像。创建成功时即预留计算容量、存储空间和 IP 地址，
实例列表及详情的 `installation_pending` 为 true。
当前 Owner 可通过 `GET /api/v1/servers/{serverID}/install-images` 获取 `{items,default_timezone}`，
并以 `POST /api/v1/servers/{serverID}/actions/install` 提交 `{image_id,timezone?,ssh_key_ids?}`；
需要 `Idempotency-Key`，返回 `{operation,reused}`，`operation` 使用客户可见投影。安装沿用实例身份、Owner、
容量和地址。若安装取消或失败且已确认未产生后端实例，实例回到待安装并保留预留。
管理员或操作员可用 `DELETE /api/v1/servers/{serverID}/preallocation` 取消未提交的待安装实例，
需要 `Idempotency-Key`，释放预留并返回删除后的 Server。`held` 期间手动取消返回 HTTP 409，冻结前已受理的终止任务可继续执行。提交后沿用普通 provisioning 的操作与恢复流程。
管理端实例列表和详情在待安装期间显示预选的宿主机与套餐。客户投影保留实例身份与待安装状态。
接管已有 Server 时，套餐选项按宿主机的 `availability_zone_id` 筛选。提供资源下限时须同时传入
`vcpus`、`memory_bytes`、`storage_bytes` 和 `nics`。结果最多 50 项，套餐须覆盖已有资源。
Native 接管从候选观测和确认的磁盘、网络映射确定配置。写入时在同一事务中重新校验套餐、可用区和资源，
不符合要求时返回 conflict，不创建 Server 或 Operation。后续重装使用实例套餐的镜像策略。

公开 action 只有 `start`、`shutdown`、`power-off`、`reboot`、`reinstall`、`migrate` 和
`destroy`。批量接口只接受 start、shutdown 和 reinstall。是否允许执行由同一份实时
`allowed_actions`、Owner、Plan policy、capability、Binding generation 和 observed state 决定。
关机时，若其他控制台授权条件成立，实例详情会返回 `console_requires_start: true` 供界面保留禁用入口。
有控制台权限时，`serial_console_supported` 和 `remote_console_supported` 分别表示支持串口和远程 VNC，远程 VNC 仍受全局开关控制。
`backup_schedule_available` 表示可读取备份计划，修改仍需 `backup.schedule`。这些标志为假时省略。
实例详情中的 `hardware_changes_deferred` 为真时，设备变更保存后在管理端启动或重启时应用。

销毁任务持有实例锁期间（含注销撤销期），所有者和被授权用户的列表不再包含该实例，详情返回 404。管理员仍可查看实例，取消任务后恢复原有访问权限。

`reinstall` 请求体选择套餐允许的系统镜像和是否同时格式化数据盘：

```json
{
  "image_id": "image_1",
  "ssh_key_ids": [],
  "timezone": "Asia/Hong_Kong",
  "format_all_disks": false
}
```

`GET /servers/{serverID}/reinstall-images` 按当前套餐、Host 和实例资源返回 `{items, default_timezone}`。批量接口按重复的 `server_id` 返回所选实例的镜像交集。
同一网卡使用多个 IPv4 地址池、多个 IPv6 地址池或多个 IPv6 委派池时，查询返回 `conflict`。
重装必须提交 `image_id`。套餐未配置系统镜像或白名单为空时，候选列表为空，不能提交重装。
Linux 与 Windows 的 PVE QEMU 和 Native QEMU 可传 IANA `timezone`，省略时在受理任务时固定当前
Host 的 `guest_timezone`。批量请求省略时区时，每台实例分别使用所在 Host 的默认值。

`format_all_disks` 缺省为 `false`。PVE QEMU 保留原 guest 与 VMID；Native QEMU 保留原 libvirt domain
UUID。停机并确认磁盘身份后，系统先删除旧系统盘和启动状态，再复制新系统盘：BIOS 启动内容随系统
盘替换，UEFI 同时重建 EFI variables/NVRAM。两种后端都默认保留数据盘的原 backend object、设备槽位
和容量。设为 `true` 时，所有活动数据盘也先删除，再按原存储、槽位和容量重建，原数据不可恢复。
重装不保留旧盘回退副本。PVE QEMU 在删除旧盘前检查受管初始化盘及写入能力；缺失时拒绝准备，
不自动创建初始化盘。配置省略 `arch` 时按 PVE 的宿主机默认架构校验；显式不同架构仍拒绝。
PVE LXC 不提供重装动作。

Native QEMU 重装按当前套餐的 vCPU、内存和 Host 的虚拟化默认值生成新配置，使用所选镜像的固件和初始化方式。
保留 ServerID、UUID、系统盘容量、网卡身份与网络分配、自动开机设置、描述和标签。
已接管的 VF 实例执行相同流程，原机可以没有 Cloud-init 盘。重装前须有符合套餐的网络分配。
原机已有 TPM 时，重装保留 TPM 状态，只允许选择 TPM 型号和版本相同的镜像。

PVE QEMU 重装前核对网卡设备配置，允许 `ipconfigN` 保留已释放的地址。重装按当前 IPAM 分配更新或删除
`ipconfigN`，结合本次凭据生成初始化盘，写入后核对设备和地址。请求者有启动权限时，启动是同一重装任务的最后一步。
启动失败或结果无法确认时，Panel 仍提交已写好的磁盘与新 Binding，并在重装任务上报告启动错误。

重装新请求在受理事务内复核实例未 held、未 suspended，否则返回 `conflict`，不提交任务或资源预留。
已受理的同输入请求返回原任务；后续冻结不取消该任务，也不阻止其先应用硬件再执行重装。

`migrate` 请求指定目标 Host、当前配置 revision 和迁移方式。所有迁移都要求架构一致。
Native Host 之间按目标能力匹配，已接管的 VF 实例沿用 Native 路径。冷迁移 `cold` 在复制前关闭源机，
目标须支持原机型、CPU 模式和固件。在线迁移 `hybrid` 仅用于运行中的 Native 实例，要求 CPU 和机型 ABI 兼容，
由 libvirt 复制可写盘。只读初始化盘由两端 Node 在启动磁盘镜像前通过迁移加密通道单独复制，已挂载的 ISO 使用目标上的同版本副本。
两种模式都按目标 Host 的网络和存储映射落地，共享池保留原租约，未分配的地址族保持为空。
在线迁移不换址。已有 IPv6 委派时，目标网络须共享委派池和中转地址池。

同一源网络的网卡一起迁移，不同源网络不能合并到同一个目标网络，原本隔离的网桥或 VLAN 也不能合并。
Native 迁移优先保留已有地址，换址需求相同时优先匹配同名网桥，仍有歧义时拒绝迁移。
源机开始迁移前，目标预检明确拒绝时任务失败并释放实例锁及目标预留。临时通信故障可重试。

Native 冷迁移若需要换址，须有平台托管的 Linux NoCloud 初始化盘。首次请求返回 `409 native_migration_ip_change`，
确认后以 `allow_ip_change: true` 重提。目标 Node 只更新复制到目标的初始化盘网络配置。目标地址池不足时拒绝迁移。

PVE 同集群迁移使用
`offline`（已关机 QEMU/LXC）、`online`（运行中 QEMU）或 `restart`（运行中 LXC）。每张网卡须在目标 Host
找到唯一兼容的本地 Network，网桥、VLAN、已分配的地址族和 IPv6 前缀长度须匹配。两端共享同一个地址池时沿用原 IP、租约和 /24
分配，确认迁移后同步切换 Binding 和 Network。显式 rebind 也沿用共享地址池。目标网络缺失、匹配不唯一或没有
足够可用地址时返回 `409 pve_migration_network`。

PVE 迁移需要换 IP 时，首次请求返回 `409 pve_migration_ip_change`。明确确认后以 `allow_ip_change: true` 重新提交，
Panel 从目标地址池随机预留需更换的地址。换 IP 只支持 `offline`，运行中返回 `409 pve_migration_ip_change_offline`。
目标 Node 确认来宾网络配置更新后才提交 Binding 和租约。PVE QEMU 使用平台托管的 Linux 初始化盘。

`PUT /api/v1/networks/{networkID}/prefixes/{prefixID}` 把同一可用区的已有地址池关联到后端类型相同的兼容网络，
要求 `providers:write`。各节点保留自己的网桥映射，所有关联网络共用地址范围、保留区间和占用状态。

迁移受理在事务内先核对幂等回执，再核对当前实例资格和目标 Provider。已受理的同输入请求
返回原任务；新请求在实例 held 或 suspended 时拒绝。已受理任务不因随后进入 held 而取消。
Native 在线迁移的目标库存时间按数据库微秒精度核对，仍要求暂停目标的身份、代次和配置
摘要符合本次迁移，完成绑定后才进入计量基线和恢复运行阶段。

```json
{
  "target_host_id": 42,
  "expected_revision": "sha256:...",
  "mode": "cold",
  "preserve_ip": false
}
```

`preserve_ip` 只对已经停止的 PVE QEMU ↔ Native QEMU 同架构冷迁移有效。Native Host 之间迁移拒绝
`preserve_ip=true`。跨后端迁移默认随机预留新地址，原来未分配的地址族保持为空。目标网络须满足原 IPv4
数量和分配方式。普通 IPv6 优先从与原前缀等长的可用池分配，无可用地址时该网卡不分配 IPv6，套餐不变。
仅有 IPv6 的网卡因此可能变为无地址网卡。`preserve_ip=true` 要求目标池能按原 IPv6 前缀长度和原 IPv4
分配方式保留全部原地址，否则拒绝迁移。目标 Provider 启动、inventory 和 Binding 切换确认后，新租约才激活，
旧租约才释放。两种模式都保留 ServerID、NIC ID、MAC、设备槽位
和基于 NIC 的计量归属。迁移边界会结束源 Host 的 MeterSource，并在目标 Host 为同一 NIC 建立新的 MeterSource。
保留原 IP 同样遵守目标网络的地址隔离：旧 PTR 撤销尚处于 pending、applying 或 failed 时，
该地址不可预留；撤销完成后恢复可分配状态。

所有需要更换 IPv4 整段的迁移均保留每个 `/24` 内现有地址的主机位，已释放的位置保持空缺。
跨后端迁移按源网络汇总网卡需求，优先匹配双栈网络，最后匹配无地址网络。同一源网络的网卡迁往同一目标网络。
迁往 PVE 时目标网卡统一启用隔离。带宽限制须上下行对称、以整数 kbps 表示且不含峰值或突发设置。
目标网卡配置不兼容时返回 `409 pve_migration_nic_unsupported`，源端配置和计量保持不变。

PVE 跨 Provider 目标必须由本次迁移创建，已有同 VMID 实例不会被接管。创建时写入绑定
Operation、Server、Incarnation、VMID 和 Binding generation 的内部回执；初始化盘写入
成功后记录完成。重启观察和人工处置核对同一回执，不通过磁盘形状猜测归属。只有归属及
初始化完成、磁盘读回符合目标的实例才可作为完整迁移结果；未初始化目标可按已有显式
保留源端流程清理。观察不继续初始化或重放创建。`virtoka_migration_` 前缀为内部保留标签，不接受为
普通实例标签，也不计入或出现在平台展示的用户标签中。

迁移 Operation 尚未结束时，Server 详情返回 `state=running`；该阶段 Operation 持有 Server lock，
其他实例写操作不可用：

```json
{
  "state": "running",
  "created_at": "2026-09-02T09:50:00Z"
}
```

跨宿主机传输确认源文件缺失或无法读取时，迁移任务进入 `uncertain`，错误码为 `source_object_unreadable`。
实际文件短于传输清单时，错误码为 `source_object_truncated`。两种情况都保留源端与目标暂存内容供核对。

冷迁移和 hybrid 迁移只尝试一次目标启动；启动失败不会自动重试。冷迁移在目标完整落地后尝试启动，
经观察确认目标归属及配置，再切换 Binding；确认仍关机不阻止迁移完成，后续可普通启动。源端保留记录与迁移
Operation 在同一事务中落库后，Operation 进入终态并释放 Server lock。无论启动结果如何，Server 详情继续
返回 `migration`：

```json
{
  "state": "retained",
  "auto_start": "succeeded",
  "created_at": "2026-09-02T10:00:00Z"
}
```

此时源实例保持停止且不再作为 current Binding 使用，源端文件继续保留。普通生命周期操作针对目标实例，
迁移状态不会因目标启动成功而自动结束。管理员或运维员使用有权 API token 或近期认证的浏览器会话，向
`POST /api/v1/servers/{serverID}/migration-completions` 提交空 JSON 对象 `{}` ，可选携带 `Idempotency-Key` 重放同一源端删除任务；
有权 API token 可直接执行。删除失败时 `migration` 继续存在，浏览器重新操作保留交互确认；删除成功后该字段消失。
Native 跨 Provider 迁移的源清理只删除固定清单中的卷；未参与迁移的 detached 盘不会因此
标记为已删除，仍保留资源记录及存储占用。

`GET /api/v1/servers/{serverID}/ssh-key-options` 返回目标 Owner 的有效公钥，调用方须有该实例的安装或重装权限。
`POST /api/v1/servers` 与 `reinstall` action 可提交属于目标 Owner 的 `ssh_key_ids`。服务端在创建
Operation 时把所选 active 公钥复制为不可变快照；之后重命名或删除账户公钥不会改写已经提交的任务。
客户可以在重装支持 SSH 公钥的镜像时由浏览器生成 ECDSA P-256 密钥对。私钥由浏览器下载，
公钥通过 `POST /api/v1/auth/ssh-keys` 加入账户并自动选入本次重装。
该模式只用于 Linux PVE QEMU 与 Native QEMU。PVE LXC 的 clone 后配置接口不能写入初始公钥，Windows
也不接受该字段。未选择公钥时使用初始密码；重装 action 和批量重装的每一项可提交 `password`，
须为 5–1024 字节的 UTF-8 字符串，不能同时选择 SSH 公钥。省略或留空时随机生成。
明文只作为瞬时执行输入处理，不写入 Operation input、审计或 dispatch JSON。
相同幂等键沿用首次受理的密码；改用另一密码须提交新的幂等键，任务记录不保存密码摘要用于比较。

安装和重装的初始密码绑定当前 Owner 与 Binding generation，以 credential keyring 密文保存。
当前 Owner 使用有权 API token 或完成近期浏览器认证后，可通过 `credential-reveals` 重复查看当前初始密码。
Guest 内自行改密不会同步回 Panel。确认写入重置或重装凭据、Owner 转移或实例销毁会擦除旧密文。
提交了 SSH 公钥的 Linux 创建或重装不会同时生成平台密码。初始密码没有时间期限，执行 input 在确认应用或明确失败后擦除。
升级前未被擦除的 initial credential 也不再因旧 expiry metadata 拒绝执行读取；旧加密元数据保持不变。

`POST /api/v1/servers/{serverID}/password-resets` 接受 `username` 及自设的 `password`，或以 `generate: true`
请求随机密码。首次受理的 `202` 响应只在随机生成时包含一次性 `password`，与任务回执同级。
相同幂等键重放返回原任务和 `reused: true`。自设与随机重置仅保存执行所需的加密 input，有效期 10 分钟。
确认应用或明确失败时擦除，逾期密文由维护任务清除。任务详情和实例详情均不返回重置密码。

Native 实例导入只建立平台归属，不替换原有 Provider 配置；该阶段配置权威仍是 Provider，Panel 只开放
查看、指标、电源和控制台等运行操作。`native-config-state.configuration_authority` 返回 `provider` 或
`panel`。预览、套餐校验和资源预留按持久化配置的当前 vCPU 数计算，热插拔上限单独保留。

Native `normalization-plans` 有两种固定模式。省略 `mode` 或提交 `normalize` 时只允许 Panel 已持有配置权威
的实例生成代码内固定的类型化转换，请求体可同时包含
`{"disk_policy":{"cache":"none","io":"io_uring","discard":true},"image_format":"raw"}`；
两个字段都可省略，此时只检查目标唯一的自动项，例如 Console 代理和稳定 NIC target。磁盘策略由管理员
明确选择，不按文件系统名、QEMU 版本或 I/O engine 名称推断；每个需要调整的 system/data
Volume 都必须绑定当前 StorageLocation 的 `qualification_json` 摘要，任一 Volume 不支持目标策略
时整份计划失败，不做部分转换。`image_format` 只接受 `raw` 或 `qcow2`，并且只转换没有
snapshot/backing/bitmap 依赖的当前 file Volume。计划固定源对象、目标对象、格式、虚拟容量和
StorageLocation；Node 在受控关机后写入 Operation 专属临时对象，用 `qemu-img compare` 完整比较逻辑内容，
再以不覆盖现有对象的原子 rename 提交目标，并一次性改写 persistent attachment。Provider 定义回读失败时
恢复原定义并删除目标；定义已经提交但进程中断时只按 old/new/mixed 状态对账，不重复转换。Manager 仅在
Node 成功结果与新鲜 Provider 回读一致后，原子更新同一 Volume 的对象身份和 immutable config revision。
计划绑定当前
`NativeConfigRevision`、Provider configuration digest、Host capability digest 和 Binding
generation；提交时任何事实变化都会返回冲突，不提供强制执行。
执行请求在 Store 事务内先查原幂等回执；同一请求在计划 submitted/applied 或计划期限已过后，
仍可于幂等记录有效期内返回原任务。新请求必须使用未过期的 prepared 计划，且实例为 active、
enabled、未 suspended。计划生成与查询不执行配置修改，已受理任务不因随后 held 而取消。
没有可重放回执的新请求若使用已提交、已应用或过期计划，返回 HTTP 409 `conflict`；
确认摘要与计划不同仍返回 HTTP 409 `config_changed`。

Panel 受理时确定模式，持久计划和发给 Node 的请求必须携带明确的 `mode`，不再推断缺失值。

`{"mode":"takeover"}` 在受控关机后把配置权威交给 Panel，不接受磁盘策略或镜像格式参数。对于 VF 实例，第一次 Provider
写入前，Manager 必须先保存一个完整、不可变的加密恢复包；保存失败则不执行接管。恢复包是单个 tar：
完整的 secure inactive domain XML 和全部 nwfilter 依赖文档按原始字节归档，非文件事实写入格式化的
`data.json`。结构化数据包含原始类型化配置、autostart 以及每个磁盘对象的 Volume、StorageLocation、
路径、格式和 ownership identity；`manifest.json` 绑定所有文件和结构化数据的摘要。数据库只保存这一份
归档密文，不把恢复内容拆成多份备份。恢复包不复制虚拟磁盘数据。

确认接管配置后，配置权归 Panel，无法交回 VF。加密恢复包仅保存在 Panel。
接管保留已有的机型、CPU 模式、磁盘总线、网卡型号和启动顺序。新建实例的机型目录不限制已有实例，
包括使用 i440fx 和 `host-model` 的 VF 实例。磁盘未指定 I/O 引擎时保持省略，显式变更磁盘策略时仍须指定引擎。
VF 8 实例仍在运行或暂停时，接管任务以 `provider_busy` 失败，保留原网卡策略和计量。
VF 8 默认桥接过滤中的单 MAC 地址绑定转换为 Native 地址过滤，网卡切换到 Native TAP。
接管将 VF 的 VNC 限制在本机，保留已有的 VGA 或 VirtIO 显卡。Node 使用宿主机已启用的 AppArmor 或 SELinux
动态标签，显式禁用隔离或无法识别的自定义设备会阻止转换。
明确标记为跳过 IP 过滤的网卡保留 IPv4、IPv6 和 ARP 通信，Native 继续校验 MAC 并执行平台防护。
普通 IPv6 地址只授权该地址，路由网卡另行授权已分配的委派前缀。VF 默认的子网绑定不作为额外白名单。
显式白名单和跳过过滤的授权保留至该网卡换址成功，不作为 IPAM 地址分配。
重装直接将已导入的地址写入新的 Native 初始化盘。
存在独立的 `vffw` 规则集、额外 MAC 或无法识别的地址绑定时，
接管任务在写入前以 `virtfusion_native_filters` 失败，保留原配置。
Normalization HTTP 和 UI 不接受或返回 raw libvirt XML。Node 连续
两次读取的 Provider 配置不一致时返回 `config_changed`，不会把不同时间点的共享 filter 拼成快照。

配置写入是两阶段流程：先用 `configuration-plans` 取得 current revision、typed changes 和 digest，
再原样提交 `configuration-changes`。Provider 或资源事实变化会返回 `config_changed`，服务端不会
替客户端猜测一份新配置。

Native 普通配置、数据盘创建/挂接/卸载/删除/扩容、NIC 新增/删除/策略/地址编辑和 CD/DVD 挂载/弹出，只保存
数据库目标；返回 succeeded、phase=configuration_saved、dispatch_count=0 的保存回执。保存不调用
Node、不创建文件或预留新资源、不修改 libvirt 或生效网络。Guest 内 reboot 不应用这些目标。
Native 运行或暂停时也可保存数据盘、NIC 和 CD/DVD 目标；PVE 设备操作仍要求关机。
管理端启动/重启受理应用时，Binding 查询故障保留读取错误，不返回“绑定已变化”的 409；
实际 Provider 类型或 Binding generation 不符仍返回冲突。未成功受理不会消费待应用目标。

GET hardware-changes 返回尚未应用的具体变更及 applying 状态。普通用户只收到可展示差异、设备序号和操作摘要，
不返回完整 Native 配置、存储引用、网卡策略或设备目标对象。新磁盘目标容量见 `volume.size_bytes`。
DELETE hardware-changes/{changeID} 丢弃尚未开始应用的目标，需要对应编辑权限；
普通配置支持 ?field=vcpus、memory_bytes、name、description、tags、boot_order、on_boot、guest_agent，
只丢弃选中指标，其余目标值保留；剩余目标生成新的 pending ID，旧 ID 不能覆盖新目标。最后一项
丢弃后移除整条待应用配置。成功返回 HTTP 204，无响应体。UI 每个指标独立成行，并提供对应的丢弃动作。
已开始应用返回冲突。再次保存普通配置须携带列表中该配置的 expected_pending_id，首次为空；
目标已经变化返回冲突。同一现有磁盘或网卡的编辑合并为一个最终目标；新设备分别保留。
`volume_target` 表达是否保留、是否挂接及容量，`nic_target` 表达是否保留、防火墙、保留的地址/地址块
以及待分配的前缀。`volume`、`growth`、`nic` 保留最后一次保存输入；客户端应使用目标及 `changes`
展示完整待应用状态，不能把最后一次输入当成整个设备目标。
`media_target` 按 optical slot 表达最终 ISO revision，空 revision 表示弹出；同一插槽保存覆盖前一目标。
设备支持逐项丢弃：`media.image`、`volume.size_bytes`、`volume.attached`、`volume.present`、`nic.firewall`、
`nic.ipv4`、`nic.ipv6`、`nic.present`、`address/{assignmentID}`、`block/{allocationID}`。
设备字段丢弃保持该目标 ID，事务内修改所选字段并保留其他字段；丢弃整个目标必须拥有所有剩余字段
对应的编辑权限。新设备仍整体丢弃。应用开始后均返回冲突。

管理端 start/reboot 有待应用目标时，创建启动/重启任务：确认停机、逐项应用、最后启动。
普通配置先应用，设备步骤由最终目标与已应用事实的差异产生；不会重放用户编辑历史。待删除网卡
不执行中间的换址/策略编辑。各步复用既有 Node 操作和读回校验，事务内连续交接 VM 执行锁。
资源容量及地址在实际应用时校验和分配；已经创建的设备身份及新地址写回目标。达到设备目标后移除
该待应用记录；失败停止后续执行，
保留未应用目标，用户可修改或丢弃后再次主动启动。真实写入结果 uncertain 时由对应执行子任务
保留锁及资源，父任务显示待核对；不会将普通待重启状态标为 uncertain，也不自动重试或清理。

原机 Native 重装存在草稿时先停机、应用草稿，再按生效的磁盘和网卡准备重装。中间不启动 VM。
替换资源由实际重装子任务预留，密码沿用加密执行输入，实际重装子任务生成可读取的凭据记录。
草稿应用失败则不开始重装。迁移统一受理入口拒绝任何未应用或正在应用的目标，返回 `conflict`；
用户应用或丢弃目标后可以重新提交迁移。原已受理请求的幂等重放不受此限制。
重装继续要求最终 CD/DVD 为空：已保存的弹出先应用；有待挂载 ISO 的目标时需先丢弃该挂载目标。

删除 NIC、地址或 IPv4 地址块时保留 Guest 初始化盘。Node 先撤销地址授权，Panel 收到成功回执后再释放分配记录。
Native 新增 NIC 和换址要求受管的 NoCloud 初始化盘，停机应用时同步更新地址规则和盘内网络配置。导入的 VF 自定义过滤规则仍保留原地址写入限制。

PVE 按 Guest 和设备槽位维护 `ipfilter-netN`。地址释放保留 QEMU `ipconfigN`，LXC 同步移除 `netN`
中的失效地址及对应网关。删除网卡同时移除设备和对应的地址集合。操作结果不确定时保留地址占用。
PVE 网卡不允许关闭防伪造保护。导入网卡没有平台分配的地址时，单独开启保护返回 `conflict`。
可用换址首次分配地址并同时启用该网卡的防伪造保护。PVE QEMU 换址仍要求受管初始化盘。
Panel 在 Node 核验成功后一起提交地址和防火墙状态。
超额限速期间，网卡变更和结果核验使用基础带宽与配额限速中更严格的值，解除限速后恢复基础带宽。

磁盘解除挂接（`DELETE .../volumes/{volumeID}/attachment`）仅向 administrator/operator 开放，
仍要求既有 scope、实例可操作性和 Provider 能力。Owner、用户 Token、委托用户及管理员模拟的用户
均不获得 `server.volume.detach`；用户组不能授予该动作。设备列表和硬件草稿动作使用同一鉴权结果。

Native 配置头由 immutable committed revision、可选 pending revision 和 mutable tracking policy
组成。上述四个 `native-config-*` 路径仅供管理角色使用；普通用户既不能读取完整 Native/PVE
内部配置，也看不到管理员的 Host-default rollout。显式 rollout 必须先取得 plan，再提交精确的
pending revision 和 plan digest。管理员调用 `start` 或 `reboot` 时，如果没有用户保存的硬件目标且存在有效 Host-default pending，平台
先创建普通 `server.configure` Operation；成功或在首次 Provider 写入前确定拒绝后，再原子创建一次
原始生命周期 Operation。写入结果 uncertain 时不继续启动或重启，等待对账。
带 `native_config_rollouts` 事实的内部 configure Operation 只出现在管理端与 Audit；用户任务
列表和按 ID 读取都不返回它。后续实际 start/reboot 仍作为普通生命周期 Operation 展示。

数据盘与 NIC 修改都校验 Binding generation、Provider digest/revision 和
读回校验。数据盘只允许当前可用的 PVE StoragePool 或 Native StorageLocation 内的 create+attach、detach、reattach 和 delete；不支持
缩容。PVE 与 Native Volume 都只接受最终容量更大的扩容请求；PVE 设备名由 Node 根据受控
backend object 在当前配置中唯一解析，客户端不能提交 Provider device 字符串。
NIC 只能引用平台 Network/IPAM 生成的 bridge、VLAN、MAC 和地址，不能提交 `netX` 或原始 Provider
配置。Native 网卡分次保存 IPv4/IPv6 换址时，未指定的地址族保留已有待应用目标，同一地址族以
最新保存值为准；请求幂等仍按调用者原始输入判断。将防火墙改回当前已应用值会移除该网卡的待应用
防火墙变更，不留下空操作。Native 磁盘和 NIC 保存为数据库目标，实际变更在管理端启动/重启的停机阶段执行；Node 拒绝在
运行中执行磁盘变更。PVE 数据盘及 NIC 继续要求关机。Native 新增 NIC 或换址在停机应用时更新受管 seed 和网络策略；
删除 NIC/IP 时保留 Guest 初始化网络，先撤销 Host 地址授权，取得 Node 成功回执后才释放 Panel 地址归属；NIC 删除仍移除虚拟设备。
Host 失联、撤权失败或结果不确定时，地址保持占用。PVE LXC 同时清除 Host 配置中的隐式地址授权。
释放与未来分配是独立操作，分配只使用已完成释放的地址，不负责清理旧 VM。
VPS Provisioning Profile 只接受 `public`/`private` Network；`management`/`transfer` 只服务基础设施，
不会进入交付选项，直接提交也会被服务端拒绝。Network topology 是管理员绑定 Provider 数据面的闭集，
不是租户可编排的虚拟网络图。PVE QEMU 与 Native QEMU 的 CD/DVD 只接受 Catalog 中已验证的受控 ISO copy，并映射到固定 optical slot；
LXC 没有虚拟光驱，因此不提供 mount/eject 动作。
`media-options` 和 `rescue-images` 使用 `ImageRevisionID` keyset 分页。重装镜像必须满足当前套餐的资源、QoS 和逐网卡地址权益，列表与提交使用同一判定契约。
`media-options` 返回套餐允许且宿主机已有副本或可按需下载的 ISO。提交挂载时再次核对套餐、镜像版本和目标宿主机，同一存储复用正在下载或已就绪的副本。
Native 在管理启动或重启时固定待挂载的副本，所有 ISO 就绪后才停机应用变更。下载失败会结束本次应用，保留待应用配置。
已受理的镜像导入按固定版本完成；下架后，已挂载或正在应用的副本保留到引用释放。弹出只校验挂载归属。
PVE 迁移或重新绑定后，弹出在当前 VM Host 执行，仍核对原挂载 ISO；不要求原副本属于当前 Provider 或原存储仍可用。

`addresses` 只对当前 PVE QEMU 或 Native QEMU Binding 执行一次按需 Guest Agent 查询。控制台 ticket 短期、
一次性并绑定 principal、Server 和 generation；`GET /api/v1/console/{consoleID}` 是受 Origin 和
权限保护的 WebSocket upgrade。
响应中的 `password` 由 noVNC 自动使用。Native TCP VNC 返回已保存的服务密码。libvirt 为实例生成的
Unix socket 可以没有 VNC 密码，此时返回空字符串，仅允许通过持有一次性票据的已登录浏览器访问。
`POST /api/v1/servers/{serverID}/serial-console-tickets` 为已运行且具有串口的 Native 或 PVE QEMU VM 开启浏览器终端，复用 VNC 的会话授权、一次性票据和连接撤销校验。文本输出和登录依赖来宾镜像配置。

新建 PVE QEMU VM 配置 `serial0: socket`，显卡继承模板。打开串口时 Node 读取当前配置并在本机认证 PVE `termproxy`。串口响应的 `password` 为空。Native 通过 libvirt 打开串口，被已有会话占用时返回 `409 serial_console_busy`。串口不可用时返回 `409 serial_console_unavailable`。
PVE 返回其代理接口签发的短期凭据。`expires_at` 约束本次控制台票据，不代表 Native 服务密码到期。
内置 WebSocket 入口仍要求浏览器 session 和一次性 ticket。
票据按创建请求的有效身份授权。管理账户从用户门户创建票据时，后续 WebSocket 连接及权限
复核仍受用户归属、委托和套餐限制，不因重读原始会话而恢复管理权限。

Native 外部 VNC 由 Panel 全局 `remote_vnc_enabled` 控制，默认 `true`；管理员通过既有系统设置
PATCH 接口按 revision 修改。关闭后拒绝新外部连接，现有连接在下一次策略检查时关闭（周期 5 秒）；
关闭后再开启也不会保留旧连接。内置控制台不受此开关影响，PVE 仅提供内置控制台。

有 `server.console` 权限的调用者通过 `GET /api/v1/servers/{serverID}/remote-console` 读取
`enabled`、相对 WebSocket `url` 和 VNC `password`，响应禁止缓存。全局关闭时只返回
`enabled:false`；PVE 和没有 VNC 密码的 Native 实例返回 `capability_missing`。地址绑定当前 Owner 分配，重复读取/连接不换地址或
密码；Owner 转移后旧地址失效。每次连接解析当前 Binding，迁移后的新连接使用当前位置；已建立
连接在 Binding 变化后结束。新目标 VNC 服务的密码可能变化，应重新读取连接信息。

`GET /api/v1/remote-console/{assignmentID}` 是外部工具使用的 binary WebSocket upgrade，
不要求 Panel session、Origin 或一次性票据；工具须支持 VNC over WebSocket，并自行向后端完成
VNC 密码认证。Panel 不解析、代填或验证 RFB 密码。该路径沿用 Owner 的控制台策略和现有连接
容量/空闲限制，审计只记录外部连接，不将其认定为某个登录用户；凭据不进入数据库或审计。

VM 备份统一选择备份空间（`BackupRepository`），创建与计划提交 `repository_id`，没有本地/远端模式字段。
PVE 备份必须包含请求中的全部受管磁盘。Node 在提交 vzdump 前检查实际配置；存在被排除的盘时，
Task 以 `failed / config_changed` 结束，不生成缺盘备份。QEMU 磁盘默认包含，LXC 数据挂载点需
开启 backup；平台新建或重新挂接 LXC 数据盘时设置 `backup=1`，备份本身不修改该设置。
`DELETE /api/v1/servers/{serverID}/backups/{backupID}` 要求备份属于路径中的 VM；归属不匹配返回 `404 / not_found`，不创建删除任务或改变备份。有权限的手动删除允许删除最新或最后一份 ready 备份，仍检查活动任务和增量链依赖。自动保留策略继续保护最新 ready 备份。

VM 删除后，administrator/operator/support/viewer 仍可通过备份列表接口读取保留的备份，要求
`servers:read`；administrator/operator 可删除这些备份，同时要求 `servers:write`。历史备份
使用原 Binding generation、固定仓库版本及执行 Host，不要求 VM 存在当前 Owner、套餐或 Binding。
活动 VM 的删除权限及限制不变；普通用户仍按当前 VM 授权，不因保留备份取得删除后访问权。

Native 恢复后的磁盘容量等于选定备份的 manifest 容量；较小备份的容量更新只在精确匹配的
Node 成功回执下提交，普通磁盘编辑不支持缩容。Native/PVE 恢复均按目标存储计算新增容量，
已受理、未结束的恢复增长量计入该存储占用；较小目标不会在恢复完成前提前释放原容量。
Native 增量备份选择基线时检查完整依赖链；已知中间成员损坏或丢失时创建独立全量备份。已受理增量在首次生成 dispatch 前发现依赖链不可恢复时，以 `failed / backup_chain_unavailable` 结束，释放本次资源占用并擦除仓库输入凭据，不向 Node 派发，也不改写已受理意图为全量。已有 dispatch 的任务继续按执行结果对账。
自动保留遇到缺失依赖的 ready 备份链时，保持该 VM 的备份不变并继续处理其他 VM；不自动删除坏链或把 missing 备份改回 ready。无效血缘和数据库错误仍作为错误返回。
VM 备份上传失败以 `failed` / `backup_publish_failed` 结束；若本次上传对象清理失败，错误码为 `backup_publish_cleanup_failed`，保留失败 Task 的待处理标记。终态释放 VM 操作占用，重试创建新的备份与 Operation。
目录、挂载路径或远端协议由管理员在空间配置中指定；普通实例操作不接收路径。Native 允许空间与磁盘使用同一文件系统，仍校验 Host 归属、挂载身份与源/目标文件隔离。
备份大块数据由 Node 直接写空间，不经过 Panel。Restore plan 固定停机 revision 和
`replace_all` policy；恢复覆盖当前磁盘，ServerID、Binding、VMID/domain UUID 与 incarnation/generation 保持不变。
PVE 以 `force` 向当前 VMID 提交恢复任务；底层卷对象由 PVE 管理，完成后读回实际对象。Native 写回原受管磁盘路径，完整写入和配置读回后记录完成凭证。
PVE 恢复前按当前后端卷身份固定每个 Volume 的设备槽位，完成后按同一槽位记录替换后的卷对象；
不依赖数据盘的字符串排序或逻辑编号排列。磁盘槽位不符时不提交猜测的 Volume 归属。
PVE 当前只支持所有目标磁盘位于同一后端存储的恢复；多存储目标在受理时返回 `409 / conflict`，不创建恢复任务。该限制不影响创建备份。
磁盘布局必须与目标相符；不为布局不匹配自动另建实例或新卷。部分写入不自动重投，不声称回滚成功；确认执行结束后以失败结束，允许用户重新恢复。
恢复数据已确认完成但实例未达到请求的电源状态时，Node 返回完整磁盘事实及实际电源状态；Panel 经库存核验提交磁盘记录后，以 `failed` / `restore_power_failed` 结束 Task 并释放占用。用户可单独启动实例，不必重新恢复磁盘。仍有后端任务或无法确认执行结束时保留 `uncertain`。
Node dispatch 建立前，若确认的 Binding、停机状态或配置 revision 已变化，恢复 Operation
以 `failed` / `config_changed` 结束并释放操作占用，当前 Binding 与磁盘保持不变。
连接失败或无法验证的观测不作为配置变化证据；已有 dispatch 的任务继续按执行结果对账。

## Operation 与通知

Operation state 为 `queued`、`running`、`cancel_requested`、`succeeded`、`failed`、
`cancelled` 或 `uncertain`。终态操作的 Retry 创建新 Operation。迁移源清理结果为 `uncertain` 时，
再次确认沿用原 cleanup Operation 和资源锁；同一次确认的重复投递不再次执行删除。
平台角色按既有角色与 scope 读取保留期内任务及步骤，不依赖 VM 是否仍有当前 Owner 或 Binding；
VM 删除不会使管理员已可见的任务详情失效。普通用户仍按当前资源访问权限查询。

租户领取任务输出凭据时，在领取事务内重新核对当前 Owner；权限检查后若所有权已经转移，
返回冲突且不消费凭据。初始密码继续遵循当前 Server 的凭据读取规则。

允许取消的开机、关机和重启任务已由 Node 受理但尚未执行时，取消会由 Node 持久化确认后结束，并释放占用，不必等待 Provider 任务编号。Node 的执行边界涵盖开机前的网卡策略写入；越过该边界后，不按排队任务直接取消，继续通过已有任务观察与 Provider 取消流程处理。
请求发送期间进入 `cancel_requested` 后，如果收到 Node 明确未执行的拒绝，仍以原拒绝原因结束为 `failed` 并释放占用；不把取消意图当成已经取消或继续等待不存在的 Node 任务。
用户关机及单实例正常关机由 Node 等待实际 `stopped` 后才报告成功。Native 期限为两分钟，控制连接断开不取消等待，超时不自动断电；PVE 不传 `timeout` 或 `forceStop`，使用原生正常关机。Panel 将已确认完成的电源动作与最新状态观测分别记录，后续 Guest 自行关机或其他电源变化不会让原任务永久占用实例；Binding 身份、观测有效性及新鲜度检查保留。

批量关机每次最多受理 50 台，每台形成独立 Operation，没有整批共用的 Guest 关机倒计时；排队时间不计入 Native 单台执行期限。
Native Node 持久记录派发边界后即返回非终态回执，在后台等待实际关机；等待不占 Panel 调度调用或 Node 普通后台任务名额。每 Host 最多 32 个短时 libvirt 调用，每台的正常关机等待从下发完成后独立计时，慢 Guest 不阻塞后续下发。重复请求仍读取同一任务，不启动第二个 worker。
调度上限为全局 32、每 Provider 16、每 Host 4，与其他普通任务共享。administrator/operator 经管理端批量提交的 shutdown，每台正常关闭后最多等待 180 秒，仍运行时强制停止。Native 额外保留一分钟用于强制停止与确认；PVE 提交 `forceStop=1, timeout=180`，由 PVE 执行。HA 管理对象仍由 PVE HA 处理。失败重试保留关机语义并重新检查管理权限。用户端批量关机不强制停止；管理员切到用户端也按用户权限处理。单实例接口不能通过请求体启用强制超时策略。
显式强制断电是独立动作。Native `reboot` 使用另一契约：优雅停机等待一分钟，仍未停止则断电后重新启动，不应与 `shutdown` 混用。

PVE 的 HA 路径会自行启用超时强停，因此纯正常 shutdown 必须先确认 `ha.managed` 为 false。HA 接管或无法确定时返回 `capability_missing`，不提交关机；管理端批量 shutdown 仍支持 HA。此行为同时适用于 QEMU/LXC，不绕过 HA 自行操作其 Guest。

Task 的 `attention` 独立于执行 `state`：`operation_failed` 表示失败待处理，`operation_uncertain`
表示结果不确定，`migration_artifact_cleanup_failed` 表示迁移临时文件清理失败。无问题时省略。
`host.workspace.cleanup` 是 Node 临时目录回收失败的 Host 级 Task，使用 `operation_workspace_cleanup_failed` 待处理原因；同一 Host 的持续故障合并为一个任务，保留 Host 标识与首次错误中的路径。Node 确认清理恢复后自动标记已处理，保留原失败记录；未知或失联不解除标记。已接入 Host 的待处理清理不能手动跳过；Host 移除后可按普通失败任务人工处理。该任务不占用 VM 或 Host 执行锁，不改变原备份、恢复或镜像任务的结果。
`GET /api/v1/operations?needs_attention=true` 在分页前按该条件筛选；Dashboard 的
`attention_operations` 返回管理端精确待处理 Task 数量，同一 Task 的多个问题只计一次。
列表支持 `state_group=active|completed` 和最长 256 字节的 `q`，均在分页前筛选，并绑定到分页游标。
`match` 与其他列表共用翻译标签映射，可匹配任务类型、状态、阶段、错误码和派生的待处理标记。
管理角色还可匹配发起人类型和资源类型；普通用户搜索不使用这两类隐藏字段。翻译条件也绑定游标。
`active` 包含排队、运行、取消中和结果不确定；`completed` 包含成功、失败和取消。
`q` 不区分大小写，以字面子串匹配任务 ID、类型、状态、阶段和错误码；管理端还匹配错误详情与资源 ID，
普通用户的搜索不匹配其响应中隐藏的字段。
管理员/operator 可通过 `POST /api/v1/operations/{operationID}/review`（空对象、可选 Idempotency-Key、
`operations:write`）将明确失败标记已处理，保留失败结果和审计。结果不确定的 Task 必须走原有
恢复入口；迁移临时文件清理未完成的 Task 必须等清理确认成功，不能用标记已处理跳过。首页顶部横幅链接到
`/admin/tasks?tab=attention`，其他页面只显示“待处理”标签与操作入口。

`backup.verify` 只有健康检查结果为 `healthy` 时成功；文件损坏或缺失时返回失败 Task，
错误码分别为 `backup_corrupt`、`backup_missing`，阶段为 `verification_failed`，并进入“待处理”。
读取失败或校验返回无效结果分别使用 `backup_verify_failed`、`backup_verify_result_invalid`，均为明确失败并释放备份占用，不改写上次健康结果。
该定期任务的 `retry_allowed` 为 `false`，由备份调度器按周期再次创建检查任务。
Node 自主产生的计划任务同样返回 `retry_allowed=false`、`cancellation_allowed=false`；其来源是历史计划与时间点，没有 Panel dispatch。计划变更只影响未来时间点，已受理任务继续由 Node 收尾；需要再次操作时从实例入口创建新任务。
通用 Task 重试仅支持电源、暂停/恢复和创建备份；需要新计划、确认信息或凭据的任务不声明该能力。

实例详情的 `backup.plan.assign` 表示管理员或运维可通过 `PUT /api/v1/servers/{serverID}/backup-plan` 分配备份策略，尚未分配策略时也可获得此动作。`backup.schedule` 控制已有策略下的执行时间设置。

`PUT /api/v1/servers/{serverID}/backup-schedule` 允许管理员和操作员在备份方案配置的执行窗口内编辑排程。启用排程时须满足方案配置的周期上下限。客户编辑还要求备份方案启用排程自助权限，并拥有该实例或获得 `backup.schedule` 授权。

`GET/PUT /api/v1/servers/{serverID}/backup-schedule` 的计划对象增加 `delivery`：`panel` 表示尚未委托本地执行的旧 Node 路径，`pending` 表示期望计划尚未获得 Node 应用回执，`applied` 表示已应用。保存计划可在 Host 离线时成功，生效状态仍为 pending；恢复连接前 Node 继续原授权。该字段对管理端与用户端都可见。
Native 镜像删除中断后，确认原镜像完整保留时以 `failed` / `image_delete_incomplete` 收尾并释放占用；只有确认文件不存在才成功。
备份重试重新检查当前策略并预留新的备份对象和仓库凭据，保留 `retry_of`；幂等键按原任务的重试路径隔离。
备份创建的幂等输入仅包含客户端选择的仓库，已经受理的请求不因后来套餐策略变化而被当成不同输入。

服务通知沿用 `/api/v1/notices` 与用户消息中心，邮件和 Webhook 使用独立投递队列。
`GET /api/v1/notices/{noticeID}` 对已完成或已撤回的通知返回 `delivery_pending`，表示是否仍有邮件等待出队或送达，覆盖该通知的全部收件人。
迁移临时文件清理失败在原 Task 上标记“待处理”，执行步骤记录 `operation_id`、`server_id`、
`failed_host_ids`、`attempts`、`error_code` 和 `next_attempt_at`，清理成功后记录 `completed_at`。
这些字段报告清理尚未确认的对象，不代表所有 Host 都已证实存在残留。后台继续退避重试，
任务执行结果不变。Webhook 的 `migration.artifact_cleanup_failed` 与
`migration.artifact_cleanup_recovered` 分别在首次失败及失败后恢复时发送相同定位信息。

恢复请求沿用原 `Idempotency-Key` 和原输入时，即使操作或迁移已经结束，也返回原恢复结果或
原恢复 Operation；当前身份与资源访问权限仍须有效。相同键改动输入返回 `conflict`。
已结束的删除任务不接受新的恢复确认，返回 `operation_uncertain`。

`GET /api/v1/operations/{operationID}/execution` 供 administrator/operator（`operations:write`）读取
原 Node 上的生命周期执行证据：实例状态、活动任务、待执行重启、配置锁及发现的残余磁盘。
Binding generation 和 Node installation 必须仍与原 dispatch 一致。
缺失任务引用时，已达到目标状态的启动/关机可对账成功；重启不会仅凭运行状态判成功。
Native 删除按原意图中固定的磁盘集合续做；PVE 配置消失不作为所有磁盘已删除的证明。

PVE 销毁和本地备份删除在缺失任务引用时自动探查。`execution` 返回 `deletion`，包含
`evidence_digest`、`captured_at`、建议 `outcome`、对象/存储和观测范围 `scope`；没有建议结果时
不能确认。探查完成后生成关联原 Operation 的站内通知。PVE 实例的 `pve_current_storage`
只覆盖当前可见的配置和存储；历史 intent 没有完整磁盘清单，不可访问或已移除的存储由管理员核实。
本地备份的 `exact_backup_archive` 核对原对象标识、标记、大小和摘要，并检查该存储的删除任务。

`POST /api/v1/operations/{operationID}/resolve-deletion` 携带可选 `Idempotency-Key` 和
`{ "reason": "处置原因", "evidence_digest": "sha256:…" }`，要求 administrator/operator、
`operations:write` 和近期动作认证，返回 `202`。确认结论由自动探查决定，不接受任意终态。
Node 持久化确认后后台重新探查；证据一致时结束原任务，否则重新等待确认。对象仍存在时记录失败并
保留对象；对象缺失时按确认结论收尾，Panel 继续执行原库存、计量和备份状态提交检查。
确认及其完整证据写入审计；不重新发起删除。普通电源执行已停止且结果未确认时自动以 `failed/execution_stopped/execution_result_unknown` 结束，并在更新观测后释放占用。

Native 数据盘创建/挂接或删除任务为 `uncertain` 时，`execution` 可返回 `volume`：
磁盘身份、容量、原变更、配置摘要、核验时间及 `evidence_digest`。核验要求原执行器已停止、VM
已关机、持久化配置未改变且没有引用该盘，并在原存储位置确认磁盘身份、格式和容量。
无法核实时拒绝确认，保留原任务及资源占用。

`POST /api/v1/operations/{operationID}/retain-volume` 接受可选 `Idempotency-Key` 和
`{ "reason": "处置原因", "evidence_digest": "sha256:…" }`，要求 administrator/operator、
`operations:write` 和近期动作认证，返回 `202`。Node 只读复核证据后持久化
`failed/volume_retained`；Panel 将磁盘保留为 `detached` 并继续计入容量，移除该次待应用项，
结束失败的启动/重启任务，其余未应用项保留。后续挂接或删除使用实例磁盘入口。
此操作不写磁盘、不重放挂接或删除；原请求为 `discard` 时，不保证盘中数据完整。
确认响应丢失后，同键、同输入可读取已持久化结果继续收尾；证据变化返回 `config_changed`。
确认原因写入审计，完整磁盘证据保存于原 dispatch 的结果记录。

实例 PVE 锁查询与解锁接口仅供 administrator/operator（`servers:write`），由对应 Host 的 Node 执行，要求 `server.unlock` 能力。
GET 返回 `binding_generation` 和 `observation`；POST 携带可选 `Idempotency-Key`、近期动作认证，以及
`binding_generation`（十进制字符串）、`expected_revision`、`expected_lock`、`reason`，返回 `server.unlock` Operation。
Node 在 PVE 配置 flock 内再次检查活动 worker、待执行重启、配置 digest 和锁类型后移除配置锁，
等价于 QEMU 的 `qm unlock` 或 LXC 的 `pct unlock`。配置变化或任务仍执行时拒绝。
解除 PVE 配置锁不改变原业务任务、Binding、磁盘或平台资源锁；不接受任意 shell 命令。
请求重放沿用原 Operation，不会再次移除后来产生的新锁。

同一身份、方法、路径、输入和 `Idempotency-Key` 的 Server 写请求返回已受理的 Operation，
不因该任务自己的锁或后续运行状态变化而再次要求执行条件。仍校验当前资源读取权限和
`servers:write` scope；换键是新请求，输入不同则冲突。重放不会重新生成密码或执行 Provider 写入。
任务详情、步骤和已受理请求的重放只检查当前角色、scope、Owner 或有效委派及实例交付可见性；
不加载当前套餐、备份策略或宿主机执行状态。新请求仍检查完整的业务执行条件。
rebind 与迁移任务只有一个稳定 Server 资源，提交前后均按该 Server 的当前权限校验；详情与 steps 使用同一权限边界。

`GET /api/v1/queue/events` 返回所有仍在保留期内的 outbox event。
每项包含 event ID、kind、aggregate identity、`pending` / `delivering` / `delivered` / `failed`
状态、入队时间及可用的投递完成时间；内部 payload 不通过该管理列表返回。

`secret-claims` 支持 `initial_credential` 和 `rescue_credential`。实例所有者也可通过 Server 的
`credential-reveals` 重复读取当前初始密码。对应任务的初始密码已被替换时，领取返回 `404`。
救援密码在 Operation 成功且凭据确认应用后允许领取一次，失败或过期会擦除。
`uncertain` 时保持加密且不披露，也不自动重放。随机重置生成的密码在首次受理响应中交付。

同时最多启用 128 个 Webhook，停用后释放名额，重新启用时再次检查。历史端点保留在列表中。
Webhook 只接受受控 HTTPS URL，禁止 redirect、环境代理、私网和 metadata 地址，并在每次连接时
重验 DNS 与实际 dial IP。平台使用 HMAC 签名且至少投递一次，接收端必须按 event ID 幂等。
签名输入依次为 `X-Virtoka-Event-ID`、换行符（LF）、`X-Virtoka-Timestamp`、换行符（LF）和原始请求体。
`X-Virtoka-Signature` 为 `v1=` 加 HMAC-SHA256 的小写十六进制值。

停用 Webhook 或邮件驱动会停止尚未开始的投递。已经取得 lease 的投递保留真实结果：发送成功记为
delivered，发送失败不再重试；worker 中断时，lease 到期后收敛为 failed。停用不能撤销已发出的通知。

邮件驱动为 `disabled`、`sendmail` 或 `smtp`。Sendmail 只调用固定系统路径，不接受可配置命令；
SMTP 密码不返回，`has_password` 仅表示凭据是否存在。`event_kinds` 是当前启用事件，
`supported_event_kinds` 是当前版本允许写入的完整事件集合。必发事件不能从该集合移除，用户只能
关闭模板目录中标记为 optional 的通知。提交 event_kinds 缺少任一必发事件时返回
400 validation_failed，维护及公告事件不再为旧客户端自动补入。内置模板带版本并提供 `zh-CN`、`en-US`；数据库只保存
显式覆盖，DELETE 恢复当前版本的内置模板。`tls_mode=none` 只允许匿名 SMTP；带用户名的 SMTP
配置必须选择 STARTTLS 或 implicit TLS，否则保存时直接拒绝。

所有角色的浏览器账户都可通过 `/api/v1/auth/notifications` 修改自己的邮件语言及可选事件。
通过 `/api/v1/users/{userID}/notifications` 修改其他账户仍限管理员；API token 不可修改账户邮件偏好。

邮件模板在真实受众数据下无法渲染，或渲染后的标题、正文超限时，该封投递记为 `failed`，
错误码为 `mail_render_failed`，记录投递失败状态。没有可发送内容时不保存替代标题或正文，
也不自动重试同一封邮件；其他邮件和 Webhook 继续投递。此规则同时适用于入队和发送前的受众复核。

## User、Plan 与 Provisioning Profile

首个管理员属于普通 User 资源，只由安装流程标记为初始账户。User lifecycle、Owner assignment 和管理员角色互不
替代。Plan 与 Provisioning Profile 的 draft 可变；发布 revision 不可变，Server 只引用 revision。
所有 Provider 的 Profile `system_disk_size` 必须为 1 MiB 到 1 PiB，且按 MiB 对齐；不支持的大小
在保存草稿时返回 `400 validation_failed`，不会发布成无法派发的开通配置。
`PlanSpec.system_images.allowed_image_ids` 是必填的 Catalog Image ID 白名单，适用于安装和重装。默认套餐草稿使用空数组，空数组禁用相应镜像选择。
`availability_zone_ids` 为空或省略时适用于全部可用区。
`GET /api/v1/catalog-images?kind=bootable&purpose=provisioning` 在分页前按当前有效镜像修订的用途筛选，
不返回仅供救援的镜像；支持的 `purpose` 还有 `rescue` 和 `install_media`。
`PlanSpec.networks` 是必填数组，长度必须等于 `PlanSpec.resources.nics`。每项使用
`ipv4_addresses`（0 到 64）或 `ipv4_24_units`（0 到 4）表达 IPv4 权益，两者不能同时非零；另有可选的
`ipv6_prefix_length`（1 到 128，0 或省略表示不分配 IPv6）和 `ipv6_optional`；超出前缀长度范围
返回 `400 validation_failed`。两种地址族的权益均可为零。Profile 为每张网卡指定网络，按需选择地址池。
选中 IPv4 地址池时按套餐数量和分配方式交付。选中 IPv6 地址池时匹配其前缀长度，有委派时改为匹配实际委派的子网长度。
`ipv6_optional=true` 要求套餐指定 IPv6 前缀长度。此时所选 IPv6 地址池或委派池容量不足，创建仍可继续，
该网卡不分配 IPv6 地址和委派前缀。其他配置错误仍返回 conflict。Native canonical seed 配置同一网卡分配的全部 IPv4；PVE
整段 IPv4 按 routed block 交付，只把主 IPv4 写入 `ipconfigN`，其余地址由 IPAM 和 anti-spoofing
策略绑定，需要在 Guest 内配置。
整段分配的初始响应按 allocation 和 `/24` Unit 汇总；具体地址通过 NIC `addresses` 接口分页读取。
受管实例至少保留一张网卡。网卡增删在停机时执行，提交删除最后一张网卡返回 `409 conflict`。
删除单个地址不释放其 `/24` Unit。`DELETE .../ipv4-blocks/{allocationID}` 可提交
`{"prefix":"198.51.100.0/24"}`，只释放该 allocation 中指定 Unit 的全部剩余地址及其占用，其他 Unit 保留。
`prefix` 必须是规范的 IPv4 `/24` 网络地址，非 `/24` 或带主机位返回 `400 validation_failed`；
不属于该网卡 allocation 的活动 Unit 返回 `409 conflict`。省略 `prefix` 保留释放整个 allocation 的接口语义。
地址在 Node 确认后回收；Native 沿用保存硬件变更、重启应用的流程，并可单独撤销待执行的 Unit 删除。
`PlanSpec.media.allowed_image_ids` 保存稳定的 `install_media` Catalog Image 身份；
`self_service.media=true` 时列表不能为空。保存草稿要求身份仍为 active，发布还要求每个身份至少存在一个
未退役的 ISO revision。新增的同身份 revision 自动进入该套餐许可范围；退役身份或 revision 后不再允许新挂载，
已挂载 CD/DVD 仍可弹出。
更换 Owner 只支持立即生效。`POST /api/v1/servers/{serverID}/assignment-changes` 请求体为
`{"owner_id":"...","reason":"..."}`，不再接受 `effective_at`。VM 有 queued、running、cancel_requested
或 uncertain 任务时返回 conflict；不要求 VM 关机。转移和任务受理在同一写边界内核对 Owner，
旧授权不能跨越交接继续受理。本周期完整的用量和额度归新 Owner，周期 ID、起止时间和计数不变，
也不重新发放额度；尚未生成的周期按该周期内最后一次有效交接确定 Owner。历史周期不改写。
退役的套餐或版本禁止新开通和换入。退役前已预留的实例仍可按绑定的版本首次安装，已交付实例可正常启动。
套餐磁盘额度统计系统盘和数据盘，含分离的数据盘及已预留的扩容量。Native 的初始化盘和固件卷仅占用物理存储。待安装的 Native 实例更换套餐时，存储位置的预留量包含 4 MiB 的初始化盘。

`POST /api/v1/servers/{serverID}/plan-changes` 接受 `plan_revision_id` 和 `reason`，返回 `plan_revision_id`、服务器端的 `effective_at` 和 `reused`。已安装实例另返回新的 `entitlement`。受理时更新当期流量额度，保留累计字节和结束时间。系统盘仅支持扩容。Native 在下次从 Panel 启动或重启时应用已保存的硬件；PVE 通过配置任务应用。目标套餐与现有 QoS 策略不同时，若当前设备限速在新套餐范围内，则保留限速并返回 `retains_qos: true`。VF 的 WHMCS 接入和 Nginx 前缀映射见 [API 自动化接入](api-automation.md)。

用户密码重置和 MFA recovery code replacement 均接受可选 `Idempotency-Key`。密码重置响应包含
`user` 与 `reused`。恢复码首次响应包含 `mfa`、`recovery_codes` 和 `reused=false`；相同请求重放只返回
非秘密状态、空 `recovery_codes` 和 `reused=true`，不会生成或再次披露另一套明文。
`POST /api/v1/auth/password` 的当前密码错误返回 422 `incorrect_current_password`，会话仍然有效。
密码修改或重置同时撤销该用户的 Session、API token 和尚未确认的 MFA enrollment。
登录创建会话或挑战前再次核对密码版本；并发密码变更后，旧密码的校验结果不可继续使用。

`profile-storages` 是有界搜索接口，接受 `q` 以及可选的当前 `storage_pool_id` 或
`storage_location_id`；当前引用在仍可用时始终包含在结果中。它返回统一的 `storage` 判别引用：PVE
只返回 `storage_pool_id`，Native 只返回 `storage_location_id`。`profile-resources` 要求同样的二选一查询参数和 `server_kind`，并接受可选的
`selected_image_revision_id`。订阅镜像返回目标存储当前已校验的缓存；Profile 的镜像引用在创建实例时
解析到对应系统身份的当前缓存。已停用订阅镜像不进入新选择，但已选
Revision 仍可显示并保持原值。接口只返回与该存储目标共同可调度的 Host、镜像和 Network。响应中的 `defaults` 已按宿主机 CPU、精确 Native machine ABI
和 StorageLocation qualification 约束，只用于初始化新的草稿；客户端不得把 Native path 当作
StoragePool 或自行拼接路径。

## Network 与 Firewall Policy

Native 每网卡策略在 Linux bridge 的 `prerouting` 和 `postrouting` 执行，覆盖桥接、Host 路由和 NAT 流量。同网桥实例隔离继续在 `forward` 执行。

运营商和租户防火墙都按网卡写入 nftables 链。宿主机、网络和实例范围的运营商规则会更新每张受影响网卡的链。`GET /api/v1/servers/{serverID}/network-interfaces/{nicID}/firewall-status` 对管理角色提供 Node 最近提交的策略代次、该网卡的内核读回状态及逐规则包数和字节数。该网卡的规则链被替换或宿主机重启时，相应计数归零。

套餐 `self_service.firewall` 授权当前实例所有者通过 `GET|PUT /api/v1/servers/{serverID}/network-interfaces/{nicID}/tenant-firewall` 管理该 Native 网卡的租户规则。`PUT` 用 `expected_sequence` 并发核对后每张网卡最多保存 100 条租户规则，运营商规则单独计数，返回该网卡的应用任务。只提交 `expected_sequence` 和 `enabled` 可停用或启用现有规则。省略 `enabled` 时沿用当前开关。租户规则按网卡下发到独立的 nftables 表。运营商拒绝先执行，通过运营商规则的流量仍受租户规则约束。

紧急封禁属于运营商规则。管理员通过 `POST /api/v1/networks/emergency-blocks` 提交 `scope: "global"` 和一组 `deny` 规则，即可对 Native、已接管的 VirtFusion 8 和 PVE QEMU/LXC 受管网卡批量封禁，无需修改防火墙预设。浏览器创建全局封禁须确认 `BLOCK GLOBAL`，启用双人审批且有至少两名活跃管理员时还须另一名管理员批准。生效时每台已注册、非维护且有活动网卡的目标 Host 排队一次。
Node 在独立的 nftables 表中执行临时拒绝。Native 按 TAP 匹配，PVE 按 TAP 或 veth 接口名和网卡 MAC 匹配。绑定变更、网卡增删、TAP 转换和退出维护会触发受影响宿主机异步刷新。缺少稳定 TAP 的网卡无法执行封禁，宿主机显示 `not_enforced` 和 `nic_target_unavailable`，其余可定位网卡仍执行封禁。
执行状态按宿主机最近确认的完整快照更新。其他批次下发成功时，快照内的封禁也会同步更新状态。
每次封禁共用一个原因和到期时间，有效期须超过 30 秒且不超过 30 天。去重后最多 512 条规则，规则 JSON 不超过 64 KiB。管理员可整批撤销，内核在到期时自动解除该批限制。租户规则使用单独的宿主机调度名额。

具有 `settings:read` 权限的管理角色可读取该网卡的租户规则。具有 `settings:write` 权限的管理员可提交 `expected_sequence` 和 `rules: []` 清空该层。Native → PVE 迁移要求网卡上的租户规则已清空并由源 Node 确认，包括已停用的规则。响应中的 `pending: true` 表示 Node 尚未确认所保存的版本。

`network-policies`、`firewall-policies` 和 `firewall-policy-assignments` 的全部 GET 入口要求
administrator/operator/support/viewer 管理角色，API token 还须具有 `settings:read` scope。
普通用户及管理账户的用户门户身份返回 403；这些入口不提供租户策略视图。

`GET /api/v1/network-policies/baseline` 返回当前 release 的 `PlatformNetworkBaselineV1` 身份。它是 Node
release 固定实现的强制安全契约，不是可关闭的设置。管理网和
传输网 Prefix 变化会生成新的 content revision，并为受影响 Native Host 排队完整策略快照。
同一 Network 后续添加的每个 Prefix 都对应独立下发任务，不复用之前已准备或已完成的快照。

FirewallPolicy 是稳定名称，revision 不可变；assignment 的 `scope` 只接受 `host`、`network`、
`server` 或 `nic`。规则显式声明 IPv4/IPv6、方向、协议、源/目的 CIDR、
源/目的端口、`allow|deny` 和唯一 priority。assignment 是 append-only rollout，记录共享版本或网卡局部规则。
`revision_id` 和 `local_rules` 均为空时表示清除。每次绑定或清除均按新的 assignment 记录下发；清除后重新绑定同一 revision 也会生成新任务。
同一幂等请求重放仍返回原回执。Network 与 Host/Server/NIC 是两个独立 first-match 层；NIC assignment
优先于 Server，Server 优先于 Host 默认。共享 revision 不会自动替换已有 assignment；管理员先读取
`rollout-impact`，响应包含 `targets`、`host_ids` 和 `digest`。应用全部目标时向 `rollouts` 提交
`{"impact_digest":"sha256:…"}`，目标数量不受请求数组长度限制。写入事务重新计算目标、当前版本和受影响 Host，
与预览不符或没有可更新目标时返回 409。只应用指定范围时可改传 `targets` 数组（1–1024 项），
按每项 `expected_revision_id` 整批核对。两种输入互斥，任一项变化则整批拒绝。
响应 `rollout` 包含 `rollout_id`、`revision_id`、`assignment_count` 和 `host_count`。
指定范围时还返回分配明细 `assignments` 和已排队的 `operations`（如有）。每台受影响 Host 只排队一个
当前完整策略快照。任一层的 allow 只退出本层，不能覆盖 Platform、Emergency 或 quota enforcement。
公开接口从不接收 nftables/iptables/ebtables 表达式。

`GET /api/v1/firewall-policy-assignments/nic/{scopeID}/rules` 返回当前 Native NIC 分配的 `sequence` 和
`rules`。已直接分配共享版本时，读取该版本的规则作为编辑起点。继承的 Server、Host 和 Network 规则不进入编辑列表。
`PUT` 接受 `expected_sequence` 和 `rules`，要求管理员、`settings:write` 和近期身份验证，成功返回保存的
`firewall` 和一条宿主机应用任务 `operation`。分配在编辑期间改变时返回 `409 conflict`。空列表清除该 NIC 的覆盖并恢复继承；
共享规则集应由客户端复制到编辑列表，后续编辑和清除只写该网卡分配。

Native 每台 Host 的管理与传输网络合计支持 256 个受保护前缀。超限时整笔网络或前缀变更回滚。
Network 是 Provider 范围的逻辑网卡网络，只映射到所属 Provider 的 Host。IP 组由 `network_prefixes` 表示并归属一个
AvailabilityZone；Profile、创建实例和运行时换址只能引用目标 Host 所在可用区的 IP 组。
Network 列表项包含 `provider_kind`，客户端不需要另取 Host 列表推断驱动类型。
`GET /ip-groups` 使用必填 `family=4|6` 分页返回对应地址族的网段。`allocation_mode` 区分普通地址池 `address` 与 IPv6 委派池 `prefix_delegation`。
`POST /networks/{networkID}/prefixes` 支持 IPv4 和 IPv6 普通地址池。默认不添加可分配范围，可在单个 IP 模式下同时指定 `allocation_start` 和 `allocation_end`，也可随后使用 `POST .../ranges`
的 `start/end` 按需导入单个地址或连续范围，或使用 `{"all":true}` 一次导入全部地址。
IPv4 支持 `/0` 到 `/32`，其中 `/31`、`/32` 不保留网络和广播地址。两种地址族均保留范围内的网关。整段分配只使用已完整导入 `.2–.254` 的 `/24`。
`POST /networks/{networkID}/delegation-prefixes` 接收 IPv6 父级 CIDR 和分配前缀长度。委派池不接受地址范围。`delegated_prefix_capacity` 和
`available_delegated_prefix_count` 实时计算。可用数扣除已预留、已分配和存在待撤销 PTR 的子网，同一子网只扣一次。`delegated_prefix_count` 只统计预留和已分配的子网。分配器按需切分子网，只有实际
预留或分配时才写入 `prefix_delegations`，不预生成子网记录。
`PATCH /ip-groups/{ipGroupID}/availability-zone` 只接收 `availability_zone_id`，仅允许迁移未占用且未被
交付配置或待应用网卡配置引用的池，否则返回 `409 conflict`。宿主机变更可用区时，有原区 IP、
原区待应用网卡配置或待完成放置任务也返回 `409 conflict`；不会留下跨可用区的 IP 绑定。

`GET /networks/{networkID}/prefixes/{prefixID}` 返回指定 CIDR 及其地址范围和保留记录，要求 `providers:read` 和基础设施读取角色。
网段不存在、已删除或不属于指定网络时返回 `404 not_found`。

`DELETE /networks/{networkID}/prefixes/{prefixID}` 删除一个资源池 CIDR，要求 `providers:write` 和管理员或操作员角色，
可用 `Idempotency-Key` 重放同一次请求，成功返回 `200` 及 `prefix`、可选的 `operations`。存在未释放的地址、委派或整段分配、
未退役交付配置引用或待应用网卡配置时返回 `409 conflict`。删除后列表与分配器不再暴露该 CIDR，
历史分配和审计保留；同一 CIDR 可以重新导入。管理/传输网络的保护策略通过返回的操作更新。

IPv4 与 IPv6 分开返回和管理，Prefix 的 `family` 固定为 `4` 或 `6`。普通地址池的 CIDR 与可分配范围分开保存，
reservation 是分配器必须跳过的管理事实，系统创建的 network/gateway/broadcast reservation 不可释放。
普通地址首次分配选择最早空闲地址，换址从全部可用地址中随机选择。已占用、保留、待撤销 rDNS
及本次明确排除的地址均不参与选择。共享池及原网络中重新导入的 CIDR 也遵守 PTR 撤销隔离。委派子网内所有待撤销的 PTR 清理完成后，才能再次自动分配该子网或从 VF 原址导入。
地址选择按空闲区间处理，不以逐地址扫描次数限制已登记范围。
IPv4 Prefix 的 `address_assignment_mode` 为 `individual` 或 `whole_24`。`whole_24` 接受 `/18` 到 `/24`，
并按 `/24` Unit 分配。每个 Unit 的 `.0`、`.1`、`.255` 分别保留为网络地址、网关和广播地址，
`.2` 到 `.254` 形成 253 条普通 IP assignment。一次可分配 1 到 4 个完整空闲 Unit。
`PATCH .../assignment-mode` 使用 `{"address_assignment_mode":"individual|whole_24"}`；只有当前没有
active/reserved assignment 或整段 allocation 时才能切换。切换时按新模式重建已导入范围内的系统保留地址，
保留管理员设置的 reservation 和原地址范围。
整段分配固定使用 `.1` 网关。其他网关配置需在切换前手动处理。
IPv6 网关可使用本网段地址或链路本地地址，例如 `fe80::1`。IPv4 网关必须位于本网段。
IPv6 前缀委派只用于 Native routed Network，要求同一 NIC 已分配一个 IPv6 中转地址。
Node 将委派前缀（含 `/128` 单地址路由）指向中转地址。更换中转地址保留委派及其业务地址。
宿主机的 IPv6 转发和上游路由由管理员配置。

`GET /reverse-dns-providers` 不传参数时按名称返回全部 Provider。传 `limit`（1–200）启用分页，
后续请求使用响应的 `next_cursor` 作为 `cursor`，仅传 `cursor` 时每页 50 项。
Reverse DNS Provider 当前只接受 RFC 2136 over TCP 与 HMAC-SHA256/HMAC-SHA512 TSIG。TSIG secret
创建后不再返回，数据库只保存 credential-keyring 加密密文。Network 可选择一个 active Provider；
Server 请求只能引用自己的 active IP assignment，地址的反向 owner 必须属于 Provider zone。
网卡列表及分页地址列表用 `reverse_dns_available` 标明单个地址是否满足这些条件。设置权限仍由
`server.reverse_dns` 操作权限决定，提交时重新检查地址资格。
区域归属按完整 DNS label 判断；不属于区域的请求在受理时返回 conflict，不生成 PTR 意图或后续撤销任务。
`approval_required=false` 时请求直接进入 `applying`，否则进入 `pending`，由管理员或 Operator
批准/拒绝；失败进入 `failed` 并可显式重试。用户响应只包含 address、hostname、generation、state、
时间和安全错误码，不返回 Provider、内部 NIC、申请人或审批人身份。DNS 网络失败不会改变 Server、
NIC 或地址状态，也不会自动更换 Provider。

## Catalog、Storage 与 Repository

`GET /api/v1/backups/retained` 要求 `servers:read` scope 和 administrator/operator/support/viewer
角色，按创建时间及 ID 倒序分页返回已删除实例中 `deleted_at` 尚为空的备份。支持 `cursor` 和
`limit`（默认 50，最大 200），响应为 `items` 与 `next_cursor`；每项含备份 ID、ServerID、实例名、
备份空间名、容量、状态、健康、原创建任务 ID 和创建时间。查询不依赖当前 Owner 或活动 Binding，
不授予原 Owner 历史访问权，不返回存储对象路径或凭据。删除仍调用既有
`DELETE /api/v1/servers/{serverID}/backups/{backupID}`，角色、依赖保护和幂等规则不变。

PVE inventory 每次刷新都会自动同步 `StoragePool` 引用、content、容量和生命周期，不提供手工创建接口。
创建 Native `StorageLocation` 是两阶段提交：只读 probe 返回 canonical path、mount
identity、filesystem/device 和容量；管理员确认后把 `confirmed_root_path` 与
`confirmed_mount_identity` 随创建请求提交。后端重新执行有界 qualification，只有稳定
mount 身份仍与确认值完全一致才保存，避免探测后发生路径或挂载点切换。
相同主体、幂等键和输入已有成功回执时直接返回原结果，不重复 qualification，也不要求
Node 此时在线；鉴权仍按当前权限执行。新请求的 Node 检查在数据库事务外完成，提交时再次
核对幂等回执；同键不同输入返回冲突。
每台 Host 最多登记 512 个 active StorageLocation，与 Node 完整库存上限一致；超出时创建返回
`409 capacity_exceeded`，不保存新位置，已有库存仍可同步。
`GET /api/v1/storage-pools` 与 `GET /api/v1/storage-locations` 都支持可选的 `provider_id` 和
`host_id`。Provider 过滤返回其所属目标；Host 过滤分别返回其共享池/本机池或允许根目录；两者同时
提交时取交集。过滤在分页前执行。Host 过滤使用 `hosts:read`；其它 StoragePool/StorageLocation
列表仍分别使用 `images:read` 和 `providers:read`。
宿主机页面不会从全平台第一页存储对象中做客户端猜测。

`POST /api/v1/catalog-images` 同时创建目录项和首个版本，请求体为
`{"name":"...","kind":"bootable|install_media","revision":{"source_url":"...","sha256":"...","contract":{...}}}`；
名称、来源或版本契约任一无效时不会保存目录项。响应同时返回 `image` 与 `revision`。
`GET /api/v1/catalog-images?kind=...&lifecycle=...` 可按类型和 `active|retired` 生命周期筛选。
列表与详情中，同类型、同名且均为启用和上架状态的镜像返回 `name_conflict: true`。冲突检查不受搜索和分页限制，管理员仍可按 ID 管理每个来源。
目录项返回 `enabled`，订阅镜像另外返回 `subscription_id` 和 `subscription_name`。订阅镜像的内容由上游签名目录管理，不能单独导入新版本或删除。管理员和运维可通过
`PATCH .../enabled` 提交 `{"enabled":true|false}` 控制它是否可用于新的创建、重装、救援或挂载。
`DELETE /api/v1/catalog-images/{imageID}` 将目录项置为 `retired`，禁止继续导入以及用于新的创建、重装、
救援或挂载；既有实例、历史引用和宿主机存储副本保持不变。批量删除接受非空且互不重复的
`image_ids`，逐项返回结果。`kind` 属于稳定身份，不随 revision 改变：
`bootable` 只接受 `qcow2`/`raw` 系统或救援镜像，`install_media` 只接受安装 ISO。

`GET /api/v1/image-subscriptions` 需要 `images:read`，管理员、运维、支持和只读角色可查看。返回 `items`，每项包含 `id`、`name`、`base_url`、`enabled`、`sequence`、`sync_failed`，以及有记录时的 `checked_at` 和 `synced_at`。部署配置提供的默认源 ID 为 `official`，排在首位。未配置默认源时仍可导入其他订阅。

以下操作需要 `images:write` 和管理员或运维角色，成功返回 204。

- `POST /api/v1/image-subscriptions` 接收 `name`、`base_url` 和 `catalog_public_key_pem`。地址可填公开 HTTPS 根地址或其 `/catalog.json`，公钥为 Ed25519 PEM。首次验签和入库成功后订阅才生效。地址、公钥、签名或目录无效返回 400，订阅名称或地址重复返回 409。
- `POST /api/v1/image-subscriptions/{subscriptionID}/sync` 立即检查指定源，只更新目录。暂停的源返回 409。
- `PATCH /api/v1/image-subscriptions/{subscriptionID}/enabled` 接收 `{"enabled":true|false}`。暂停会停止该源的目录检查，保留已同步镜像、缓存和各镜像启停设置。默认源由部署配置管理，对它执行此操作返回 409。

Panel 启动时及之后每 6 小时检查已启用的订阅。单份 `virtoka-image-catalog/v2` 目录最多 1 MiB，按订阅的 Ed25519 公钥验证 canonical manifest。每个订阅独立检查 `sequence`，拒绝回滚和同序号不同内容。同一版本重放不产生 Revision 或 Audit。上游新增摘要时追加不可变 Revision，移除镜像时只下架本源的对应目录项。失败保留最后一次有效结果，不影响 Panel readiness。

订阅镜像的 Revision 列表只返回当前 Catalog 指定的内容，历史任务仍保留实际使用的摘要和 Revision。
创建和重装实例时，操作固定本次使用的镜像缓存内容。
订阅镜像首次使用时按需下载到目标存储。当前版本持续保留，闲置时间不影响缓存。Panel 每周一 00:00 UTC 起检查已启用的缓存，同一存储的新版本校验成功后回收旧副本。更新失败时，创建和重装仍可使用已有的已校验副本。
管理员禁用订阅镜像，或有效签名目录移除该镜像后，Panel 回收无人引用的副本。正在克隆的任务、依赖镜像的磁盘、已挂载的 ISO 和救援会话保留所需副本，引用释放后再回收。已完成的完整克隆可独立运行。
下架期间也可以设置管理员开关。签名目录重新发布同一镜像时沿用该设置，启用后缺失副本按需下载。新挂载和新救援只接受订阅镜像当前发布的 Revision。自定义镜像继续固定指定 Revision。
相同摘要的下载 URL 可以随更高 sequence 更新，大小、格式和镜像内容契约保持不变。

Catalog Image 是稳定名称，ImageRevision 的格式不可变。订阅 Revision 在验签 Catalog 应用时已固定
SHA-256 和字节数；自定义 Revision 可在登记时提交预期 SHA-256，其实际 digest 与大小在目标
宿主机首次拉取成功后封存。
`POST .../imports` 登记平台级公开 HTTP/HTTPS source、可选 SHA-256 和 typed `contract`。
Panel 以 HEAD 检查地址和有界重定向，并从最终 URL、原始 URL 或 `Content-Disposition` 文件名的
`.qcow2`、`.raw`、`.img`、`.iso` 扩展名确定格式。响应直接返回新 ImageRevision。
首次创建、重装、救援或挂载需要该 revision 时，目标 Host 把它拉入实际 PVE StoragePool 或 Native StorageLocation；
同一存储已有 ready ImageCopy 时直接复用。Node 在 512 GiB 上限内下载并回填实际 SHA-256 与字节数；
填写预期 SHA-256 时必须一致。URL 仅以 credential-keyring 密文保存，不写入普通 Operation、Audit 或日志。`iso` 只能声明
`install_media`。`qcow2`/`raw` 必须声明 `provisioning` 或带到期时间的 `rescue`，并固定 Guest family、
architecture、登录账户、initialization、generalized、Guest Agent 与 firmware ABI。Linux 登录账户默认 `root`，Windows
默认 `Administrator`；只有镜像使用其他现有账户时才需覆盖。SSH 公钥、初始密码和后续 Guest Agent 密码重置都作用于该账户；Linux 只接受 NoCloud。Windows
只接受 x86_64、OpenStack Config Drive v2、generalized/Sysprep、Guest Agent 和已验证签名 VirtIO 驱动，
并固定 UEFI/Secure Boot/TPM 与 Hyper-V allowlist。Profile 发布和 Host placement 都重新核对这一不可变契约。
没有选择 SSH 公钥且未指定初始密码时，Panel 为创建和重装生成随机初始密码。救援操作生成独立救援密码。
Panel 以 credential keyring 密文保存 purpose-bound Operation input secret，安装、重装和救援另有用于交付的
output secret。Operation input、持久化 dispatch、Node journal、Audit 与日志只保存账户和非秘密意图。Dispatcher 调用 Node 时临时注入密码，
Node 只在内存中保留到 Provider 接收初始化配置或操作结束。
已收到 Node 回执的操作先查询持久结果，再按需重投输入。Guest 初始化和改密输入凭据过期后不可再次读取，
但仍可接受与原 Operation、input digest 匹配的成功事实；已擦除的 secret 保持 `expired`，不会重新生成。
备份创建、校验、删除和恢复的已受理任务从原固定 Repository revision 取得重放凭据，不受首次投递凭据过期影响。明确失败或确认未执行时清除任务输入中的认证凭据及加密密钥，不删除备份空间本身的配置凭据。
镜像导入的首次投递仍有期限；请求已发送后，原始下载地址保留到任务结束。只有原 Node installation 确认受理的未结束任务可在期限后重放该地址，不重建 URL，不更换镜像 revision，也不延长远端签名地址自身的有效期。

PVE QEMU 使用 PVE 管理的只读 `scsi30` 初始化盘（`serial=virtoka-init`），通过 digest-checked protected adapter 写入；该盘随普通磁盘备份、恢复和迁移，不由 PVE 开机自动重建。PVE LXC
通过同类 fd 通道调用 PVE 容器初始化，在克隆容器启动前设置 root 密码。PVE QEMU 与 Native Linux 在 NoCloud user-data 中写入随机盐 SHA-512 crypt
哈希，并设置 `disable_root=false` 与所需的 `ssh_pwauth`；SSH 公钥和密码可作用于同一账户。PVE QEMU 与 Native Windows
在 OpenStack Config Drive v2 metadata 中写入 `admin_pass`。Provider 确认接受后，Panel 擦除 input 密文；
当前 Owner 可通过 `credential-reveals` 重复读取保留的初始密码，直到后续密码重置、重装、Owner 转移或
销毁替换它。Guest 内自行改密不会同步回 Panel。后续改密共享同一份密码意图：先更新受支持的初始化通道，
再尝试 Guest Agent 在线应用。PVE QEMU 与 Native 共享受限 NoCloud 策略：账户、主机名和 SSH host key 只初始化一次，密码更新保留网络和首次启动所需配置。Windows 只支持 Administrator 的 Config Drive；
未接管的 PVE 自动初始化盘、自定义初始化和无受支持 seed 的导入实例只尝试在线应用。
在线成功后立即生效；只有初始化已准备好才返回 `pending_reboot`，需通过 Panel 重启（完整停开机）应用。
PVE LXC 使用独立容器改密通道，不承诺 cloud-init 或重启后应用。执行结束且改密结果未确认时允许提交新密码，不自动重投旧密码。
Linux 网络刷新只修改 seed 的网络内容，保留初始化身份、SSH 与密码配置；跨 Provider 迁移经认证数据通道复制原 seed 后更新网络。Windows Config Drive 尚无独立网络重执行契约，网卡增删和地址刷新明确不可用，带宽等不改变 Guest 网络的 Host 配置仍可修改。选择 SSH 公钥的 Linux PVE QEMU/Native 操作不生成初始密码。密码从不进入 argv、环境
变量。Panel 明文交付限于初始密码查看、一次性领取，以及随机重置的首次受理响应。删除 ImageCopy 前会验证 catalog ownership，
结果不明时保持 deleting 和锁，不重复删除。
普通镜像和订阅镜像使用相同的副本删除规则：正在读取的任务、挂载介质、救援会话及实际磁盘 backing 依赖会阻止删除。
已完成的独立克隆和部署配置引用不占用副本。删除后配置和历史任务保留；新部署按当前可用来源重新下载，
没有可用来源或要求现成模板时，需先补齐副本。

`GET .../copy-targets` 返回该 Revision 的全部适用 StoragePool/StorageLocation；订阅镜像返回同一系统身份的当前缓存。
每项包含统一 `storage`
引用、显示名、`provider_id`/`provider_kind`、本地存储的所属 `host_id`/Host 名称、`shared`、
`sync_available`、副本 `state`、可选 `copy_id`、任务 `operation_id`/`operation_state` 和 `verified_at`。
订阅镜像的可用缓存与 Panel 已接受的目录版本不同时，返回 `update_available: true`。
删除中返回当前 ImageDelete 任务，其余状态返回导入任务；删除完成后目标恢复为 missing。
共享池不公开临时执行 Host。客户端只提交服务端返回的 `storage` 引用，不能指定 Host 或 Provider 参数。

`POST .../copies` 请求为 `{"targets":[{"storage_pool_id":"..."},{"storage_location_id":"..."}]}`。
每个互不重复的目标独立创建 ImageImport Operation；ready 或 staging 直接复用，missing 或 failed 在当前
Host/Provider 能力允许时同步。同一 Revision 与存储的并发请求由存储边界锁串行化，只能留下一个
ImageCopy。响应使用 `207 Multi-Status`，`items` 按请求顺序逐项返回 `storage`、`operation`、`reused`
或 `error_code`，不构造跨宿主机事务。
副本创建的幂等输入固定为原始 revision 与 storage；即使复用已有任务，也记录本次请求键与该任务的对应关系。相同请求重放返回原任务，不因缓存更新、副本删除或后来重试而改指向其他任务。

`POST /api/v1/image-copy-batches/delete` 接受非空且互不重复的 `copy_ids`。每个 ready、无活动引用的副本
建立独立 ImageDelete Operation；响应同样使用 `207 Multi-Status`，逐项返回 `copy_id`、可选 `operation`
或 `error_code`。

副本删除的相同请求在 deleting、失败或删除完成后仍返回原 ImageDelete 任务；只有新请求才重新检查副本状态和活动引用。

ObjectEndpoint 与 BackupRepository 使用独立版本化 schema；PBS 只属于 BackupRepository，不能作为普通对象端点。两者的稳定 ID 只承载名称和 lifecycle，Repository/DataTransfer/Backup 固定引用不可变 revision；发布新 revision 不会静默改写既有使用者。ObjectEndpoint revision 只允许一个 typed object driver，固定远端 root/bucket/prefix、CA 或 SSH host-key pin、连接与 I/O timeout、每 Host 并发、带宽和对象大小。下载的 size limit 在传输工具读取期间执行，落盘后仍校验普通文件、精确大小和 digest；同名上传必须保持 immutable。重试与断点能力由 Driver 的真实协议能力决定，不接受可制造虚假承诺的通用 resume 开关。BackupRepository revision 只允许 `provider_storage`、固定 `ObjectEndpointRevision` 或 typed `pbs`；空间按真实 Host 归属、存储能力和挂载身份校验，可与实例磁盘共用存储。凭据按 driver 固定 schema 加密，公开响应只返回 credential kind/present；每次 Backup 同时保存稳定 RepositoryID 和实际 RevisionID。所有创建/编辑接口只接受 typed driver 配置和 resource ID，不允许客户端拼接 Provider 原始参数、逐次 URL/path、remote syntax、代理或 argv。

对象后端的备份空间响应包含 `object_endpoint`，提供当前固定端点的名称、修订号和生命周期。选择其他端点版本时，发布请求仍通过 `spec.object.endpoint_revision_id` 明确指定目标。

S3 凭据的可选 session_token 允许省略或为空；非空值最多 16 KiB，不允许 NUL、CR 或 LF。
创建端点和发布新版本均在保存前校验，非法值返回 400 validation_failed，不创建不可用版本。

## Usage、Audit 与设置

通知的创建和状态变更审计使用 `resource.kind=maintenance`、通知 ID 和 `maintenance.*` 动作名；
该资源类型包含在审计响应的 OpenAPI 枚举中。

`GET /api/v1/system/settings` 返回 `{settings}`，包含各设置的值和修订。
`GET /api/v1/system/status` 返回 Panel 运行状态及 PostgreSQL、TimescaleDB 诊断。
两个端点均要求 `settings:read` 和管理员、操作员或查看员角色。

`GET /api/v1/system/appearance` 无需登录，返回 `accent_rgb`、其 `revision`、`site_name`、
`logo_url`、`favicon_url` 和 `timezone`，供登录页和应用共用平台标识、外观与时间显示。未上传图片时对应 URL 为空，Web 端使用内置的 `/virtoka.svg`。
管理员可通过 `panel_timezone` 设置 Panel 的 IANA 时区，默认 `UTC`；显示时间和本地日期时间输入使用该时区。
`accent_rgb` 为三个 0-255 整数构成的 RGB 数组，默认 `[0,107,234]`，亮色和暗色模式使用相同值。
管理员通过 `PATCH /api/v1/system/settings/accent_rgb` 保存，提交 `value`、`expected_revision` 和
`Idempotency-Key`；其他角色不可修改。非法 RGB 返回 `validation_failed`，过期 revision 返回冲突，
均不改变已保存的值。该配置不改变成功、警告和错误等语义状态色。

基础设置沿用 `PATCH /api/v1/system/settings/{key}` 的管理员权限、修订检查、幂等和审计：
`site_name` 为去除首尾空白后的 1–64 字符名称，不接受控制字符，默认 `Virtoka`；
`site_logo`、`site_favicon` 的 `value` 为 PNG/JPEG 的 base64 data URL，空字符串恢复默认。
每张图片原文件及重新编码后的大小均不得超过 256 KiB，Logo 宽高不超过 1024 px，
浏览器图标宽高不超过 256 px。服务端检查实际图片格式、解码并重新编码后保存，
不接受 SVG、外链或任意 MIME。仅这两个图片设置允许较长的 JSON 字符串；请求总大小限制仍生效。
图片设置的 GET/PATCH 响应 `setting.value` 返回带修订号的图片 URL（默认时为空），不返回 base64。
幂等收据以图片内容摘要校验重复请求，审计和收据仅保存图片 URL 及修订等元数据。
平台标识与强调色均保存在 PostgreSQL `system_settings`，随数据库备份恢复。
`GET /api/v1/system/appearance/{asset}` 公开返回 `logo` 或 `favicon` 图片，
支持 ETag 条件请求；未上传的图片或其他 asset 返回 404。
公共 appearance 响应的 Logo URL 携带图片内容 SHA-256 `hash` 参数，
匹配当前图片时使用 `Cache-Control: public, max-age=31536000, immutable`；
不匹配的 hash 返回 404，不返回新图片。无 hash 的旧 Logo URL（包括 `?v=`）继续返回当前图片，
使用 `public, max-age=0, must-revalidate`。favicon 使用固定 URL 和 `public, max-age=86400`，
允许浏览器暂时保留旧图标。两类图片的 ETag 均为内容 SHA-256。

Panel 在启动时读取进程内外观快照，外观设置事务提交成功后使其失效，下次读取重建；
普通读取不查询数据库，也不解码图片。生产 HTML 内嵌同一快照的公开字段并预设标题、图标和强调色，
不包含图片内容或其他系统配置。HTML 和公开 appearance JSON 均使用 `Cache-Control: no-cache`，
按完整响应内容生成 ETag，支持 `If-None-Match` / 304。
前端使用 HTML 中的配置初始化，不额外请求 appearance；直接通过 Vite 运行、没有内嵌配置时请求一次。
保存成功后仅当前页面重新获取外观；没有轮询、焦点刷新或跨标签同步，其他页面在下次加载文档时更新。
浏览器页面标题组合为 `页面名称 · 站点名称`。

Usage 同时保存每张纳入套餐流量的 NIC 的 ingress/egress 累计值。每个 Usage Cycle 固化边界时生效的
PlanRevision 流量周期与额度，以及 Host 流量策略修订中的 ingress、egress 或 both 计入方向、预警阈值和
超额动作，并计算 `counted_bytes` 与 `overage_bytes`。Node 用本地细粒度计量判定和执行超额动作；Panel
只接收 quota 状态事实并用粗粒度账本展示、结算和导出，不提供远端限速命令。该平台不保存价格、货币、金额或账单。
周期按 `server_id` 归属，重装、后端重建、重新绑定和迁移后继续累计。周期到期后等待可回放的计量记录，
汇总同一计数器 epoch 内可取得的实际差值，跳过无法计算的区间，并自动结算为 `finalized`。周期汇总 `/cycles/{cycleID}/export` 适用于已结算周期。
周期详情和汇总导出从同一个数据库快照读取周期、全部 line items 和历史 adjustments。`usage.finalized` 事件包含结算状态、计入字节数和超额字节数。

`GET /api/v1/usage/hosts` 返回滚动近 30 天的 Host 用量。`usage_raw_retention_days` 接受 35–365 天，
默认 35 天，以保留统计窗口的原始 counter 边界；低于 35 天的设置返回 `validation_failed`。
缺少窗口起点证据时仍汇总已知的流量差值。若已结束的计量来源缺少窗口内的样本，或已有样本但缺少起点证据，
Host 标记为 `incomplete`。该状态优先于其他来源仍在等待样本的 `pending`。

`evidence` 及 `/evidence/export` 仅供 administrator、operator 和 support 使用。两者读取相同的诊断证据，
允许读取尚未结算的周期以排查缺口。`resolution=raw` 按 `from`/`through`
读取最多 24 小时的 Panel 原始累计记录；`resolution=day` 读取最多 370 天的精确周期区间、不可变日压缩
记录和仍保留的边界。精确区间必须完整包含在请求范围内；日压缩只返回完整落入范围的 UTC 日，
不把边缘日期的范围外流量并入结果。record 和 boundary 同时返回宿主机名称及网卡序号。服务端在返回前
校验 record/rollup checksum（包括完整性字段），范围过大时明确拒绝，不隐式截断导出。
Panel 原始记录的 `observed_at` 和 `boundary_at` 精确到微秒，`monotonic_nanos` 保留纳秒。
回放带纳秒时间戳的旧记录时，Panel 先验证 Node 原始摘要，再按入账时间精度计算导出记录的摘要。
`/hosts/{hostID}/meter/history` 通过 `source_id`、`from`、`through`、`after` 和 `limit` 读取 Node
本地一分钟历史；单次范围最多 31 天、单页最多 360 个历史块。该接口只读，不推进 Meter ACK 或 retention。

在线 setting 存 PostgreSQL 并使用 revision 做并发保护；`virtualization_defaults` 与
`traffic_policy_defaults` 是管理员维护的 typed object，`ksm_enabled` 是管理员维护的布尔值，
两个 typed object 的 value 及嵌套字段同样区分大小写、拒绝未知字段；拼写错误返回
400 validation_failed，不更新设置、Host 继承值或 revision。其余保留策略保持标量。database、listen、TLS
和 key path 只来自 TOML。Credential key 和 release
trust rotation 是高风险、可审计操作，不是普通 setting。
`PATCH /api/v1/system/virtualization-settings` 需要管理员权限，支持 `Idempotency-Key`，请求包含
`virtualization` 和 `ksm` 对象，至少提供一项，每个对象包含 `value` 和 `expected_revision`。提交的设置及其
Host 继承值在同一事务中更新，任一验证或修订检查失败时均不保存。响应返回更新后的设置和 `reused`。
正常 release trust 轮换只改变后续新版本导入使用的公钥；已导入版本继续绑定原签名公钥。
当前版本的 SSH Enrollment、手动安装包和控制面备份使用该版本的签名公钥，轮换后无需先升级
当前版本才能使用这些入口。备份数据库保留完整轮换记录，恢复不回退当前信任代次。
当前信任链最多 64 条记录；达到上限后轮换返回 conflict，原信任链与当前公钥保持不变。
轮换请求的 public_key_pem 必须是 Ed25519 公钥 PEM；格式或密钥类型不符返回 400 validation_failed。

软件更新读取当前 Panel 版本、内置 Node 版本、已安装版本的清单摘要、最新发布版本、持久化
job 状态和逐 Host Node 版本。`POST /system/update` 只接受前一次检查返回的精确 `channel`、
`target_version` 和 `expected_current_version`；只允许 administrator 调用，浏览器会话还要求近期重新认证，可选携带 `Idempotency-Key`。更新确认窗提醒管理员自行维护数据库备份，但 API 不保存无法验证的备份确认
布尔值，也不会触发一次更新专用快照。相同键和相同内容返回同一持久化任务；同一键不得改换目标。HTTP 服务只
持久化请求，不以 root 运行更新。固定的 root systemd executor 验证当前安装事实、下载
官方 release archive，并使用已安装 release trust 验证签名后迁移 schema、切换 Panel immutable slot，且仅在
候选 Panel 完成 readiness 后提交更新。随后由新 Panel 在后台向全部已接入 Host 下发 release 内置的对应
profile artifact。每台 Node 单次传输同步完成，后续更新异步执行，最多尝试三次；最终失败保留在 Node 更新记录，不影响
Panel 更新结果或其他 Node。
候选 Panel 的数据库迁移命令失败时，更新任务进入 `incomplete` 并记录原因，保留同一候选包供恢复。
`POST /system/update/recover` 不接受目标版本或路径，只能继续服务端已记录的同一 incomplete transaction。
维护或恢复启动期间，该恢复入口以及会话续期、登出不受业务 readiness 阻断，原有身份认证、角色、CSRF 和近期认证要求继续生效；普通业务写入仍返回 `503 not_ready`。
GitHub release metadata 只用于发现和下载，不能替代签名清单和摘要校验。目标版本的 SemVer 优先级必须高于当前版本。


## 版本边界

公开路径、JSON 字段、cursor、错误语义和持久化格式构成 `/api/v1` 契约；破坏性变更使用新的 API 版本。
