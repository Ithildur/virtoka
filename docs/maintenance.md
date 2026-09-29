# 计划维护

计划维护是[服务通知](notices.md)的 `maintenance` 类型。通用通知还支持一般通知和 abuse 消息、按账户/版本保存本地已读及每次访问提醒；管理入口为 `/admin/notices`，原维护地址保持兼容。本文的时间和维护状态规则仅适用于维护类型。

计划维护是服务公告。它与 Host maintenance 开关独立：发布、开始和预计时间推进均不冻结操作，不关机，不迁移实例，不改变用量周期。Abuse 与紧急事件仍由管理员手动处理。

## 状态与时间

`draft → published → in_progress → completed`；草稿、已发布和进行中均可进入 `cancelled`。只有非终态可修改。完成必须由操作者提交，预计结束时间经过后仍保留活动提示并标注超时。时间输入使用 RFC3339，数据库保存 UTC；页面按浏览器时区展示，邮件明确使用 UTC。Panel 重启后从数据库恢复状态。

每次创建、修改或状态转换增加 `revision`，保存不可变内容快照及实际 user/api_token 操作者。所有修改携带 `expected_revision`；旧版本返回 `conflict`。写入必须提供 `Idempotency-Key`，相同调用方、路径、键和输入在七天内返回同一结果，修改输入返回 `conflict`。

## 影响范围与受众

每项维护选择 1–200 台 Host 或 1–200 台指定实例，两种选择互斥。按 Host 展开的实例数不另设上限。预览和管理端受众接口返回完整列表。平台同时最多保留 200 项活动通知。标题、内容、预期影响分别最多为 160、4,000、500 个 UTF-8 字节。标题必须为单行。时间窗口结束必须晚于开始，跨度不超过 366 天。

Host 范围由当前 Binding 决定，跟随开通、迁入、迁出和销毁。指定实例范围使用稳定 ServerID，迁移或 rebind 不改变原始选择规则。Owner 由当前生效的 assignment 决定。发布前可预览实例名称、Owner 和去重用户数量。

通知 worker 启动时核对活动范围，之后每分钟核对一次，按用户合并其所有受影响实例。同一版本和相同受众无需重复入队；同版本内的实际范围变化可产生新的通知。新增用户获得当前内容；全部移出范围的原受众获得影响解除通知。仍受影响但 VM 列表变化的用户获得更新通知。通知记录保存当时的实例 ID 集合，后续归属变化不改写历史。

准备邮件及领取投递租约时，系统重新检查当前用户、Owner、最新公告版本和该用户最新通知。活动公告仅列出通知快照中仍在影响范围内的实例，全部移出时跳过投递。影响解除通知要求收件人当前已无受影响实例。解除、完成和取消通知保留历史范围。过时消息不再投递，已准备的过时投递标记 `superseded`；邮件实例名称只包含收件人当时仍拥有的实例，不包含 Host 技术信息。网络投递采用至少一次语义，SMTP 已接收但确认丢失时仍可能重复。已发出的邮件无法撤回。

## API

管理读取要求 administrator/operator/support/viewer 和 `servers:read`；管理写入要求 administrator/operator 和 `servers:write`。浏览器会话沿用角色授权，API token 无额外确认步骤。

| 方法与路径 | 输入或结果 |
| --- | --- |
| `GET /api/v1/notices` | `state` 可选；`limit` 1–200、`cursor`；返回 `items,next_cursor` |
| `POST /api/v1/notices` | `kind=maintenance,title,content,impact,starts_at,ends_at,host_ids` 或 `server_ids`；返回草稿 `notice,reused` |
| `POST /api/v1/notices/preview` | 同一内容与范围；只读，不要求幂等键；返回 `servers,server_count,user_count` |
| `GET /api/v1/notices/{id}` | 返回 `notice` |
| `POST /api/v1/notices/{id}/update` | `expected_revision,spec`；`spec` 为完整替换内容与范围 |
| `POST /api/v1/notices/{id}/{publish,start,complete,cancel}` | `expected_revision` |
| `GET /api/v1/notices/{id}/revisions` | 按 revision 分页；返回历史快照、action、actor |
| `GET /api/v1/notices/{id}/deliveries` | 分页返回版本、用户、事件、状态、错误码及入队时间 |
| `GET /api/v1/server-notices?server_id={id}` | 可重复参数，一次最多 200 台；返回 `servers` 字典，值为活动公告数组 |

实例通知逐台执行现有 `servers:read`、Owner/委派权限检查，任一越权即拒绝整次请求。普通用户不能访问管理列表、预览、历史或投递记录；实例通知去除 `host_ids`、`server_ids`，不暴露其他受众。完成或取消后活动数组移除公告，管理历史仍保留。多项维护可同时显示。

## 邮件与运维

`maintenance.published/updated/completed/cancelled/released` 为必发事件，提供中英文内置模板，可在现有邮件模板管理中覆盖内容。邮件配置须显式包含全部必发事件，用户偏好不能关闭；总邮件驱动仍可禁用。每封邮件列出最多前 50 台当前归属实例及总数。

内容版本、范围投影、受众记录和 outbox 在同一事务提交。失败复用邮件 worker 的重试及失败记录；无邮件驱动时显示 `not_sent`，队列中显示 `pending`，SMTP 成功后才显示 `delivered`。投递证据被现有 retention 清理后显示 `unavailable`，不视作送达。Webhook 沿用现有 outbox 契约，维护事件 payload 仅携带维护 ID 和版本。

管理入口为 `/admin/notices`，创建时选择维护类型。发布前先预览，维护中用“编辑”更新内容、时间或范围；实际开始后执行“开始维护”，确认服务恢复后执行“完成维护”。取消不表示完成。检查邮件投递表中的失败/未发送状态，并在现有邮件设置与通知队列中排障。

`maintenances` 保存当前状态和选择规则；`maintenance_revisions` 保存不可变内容版本；`maintenance_affected` 保存最近核对的当前实例/Owner；`maintenance_notifications` 保存每次通知的受众与 outbox 引用。历史不依赖当前 Binding 或原 Owner 仍然有效。
