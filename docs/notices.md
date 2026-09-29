# 服务通知

管理入口为 `/admin/notices`。通知可按 1–200 台 Host 或 1–200 台指定 VM 发布。VM 列表支持先按可用区、Host 或搜索词筛选，再通过既有多选栏“发布通知”携带选中的实例 ID；沿用列表最多选择 50 台的边界。单 VM 详情“更多操作 → 发布通知”带入该 VM。通知编辑器本身可选择最多 200 台。

Host 多选可覆盖多组宿主机。发布始终使用明确选择的 Host/VM ID，不因后续列表筛选或翻页而扩大范围。按 Host 展开的实例数不另设上限。平台同时最多保留 200 项活动通知。

通知使用既有版本、幂等、审计、影响范围和邮件 outbox，保留历史表名及维护事件。类型为 `maintenance`（默认）、`general`、`abuse`。输入省略类型或提醒方式时，在校验阶段分别确定为 `maintenance`、`remember`；保存、响应和历史版本均包含明确值。标题、内容必填；维护另需预期影响和有效预计时间窗口。一般通知和 abuse 消息不接受维护时间，不执行 VM 处置或创建案件。

维护保持 `draft → published → in_progress → completed`；一般通知和 abuse 为 `draft → published → completed`。非终态可撤回为 `cancelled`。一般通知结束由管理员明确操作。发布后类型不可修改，内容及提醒方式更新会增加版本。

维护和一般通知随当前 Host 放置和 Owner 更新受众。Abuse 在发布事务中保存稳定 ServerID 与当时 Owner 的快照；后续只对原 Owner 仍拥有的实例有效，不把消息转交给新 Owner，也不纳入 Host 后续新增实例。已发布 abuse 的范围不可变；如需扩大受众，应另发消息。`GET /api/v1/notices/{id}/audience` 返回实际受众，含当前可见实例名称和 Owner。

用户进入用户区时读取 `GET /api/v1/notices/inbox`，自动弹出未读活动通知。`read_policy=remember`（默认）允许用户明确“标为已读”；localStorage 使用 `virtoka.notice-reads.v1:<编码后的账户 ID>`，只保存通知 ID 和已读版本，最多 1,000 条，不存消息正文。新版本重新提醒；不同账户隔离，同浏览器标签页同步，清理浏览器数据或换设备后重新提醒。已读记录仅用于本机展示，不是服务端送达、确认或合规证据。

`read_policy=always` 在每次进入用户区的访问中提醒，不保存已读。关闭、Escape 或“知道了”仅关闭本次访问的该版本；页面内导航不反复弹出，刷新、重新登录或离开管理区后再次进入用户区会重新提醒。轮询不会不断重弹同一版本。普通通知的“稍后提醒”也只对当前访问有效。存储损坏、被禁用或已满时仍能在本次访问标记已读，下次访问可能再次提醒。

已读普通通知在 VM 详情及用户“消息中心”折叠正文，可通过“查看通知”重新阅读。消息中心沿用 `/notifications` 地址。管理端不使用用户本地已读来隐藏通知。完成或撤回后退出活动列表，管理历史仍保留。

一般通知与 abuse 共用 `notice.published/updated/completed/cancelled/released` 必发邮件事件和中英文模板；维护继续使用 `maintenance.*`。邮件合并、收件人边界、重试、过期消息拦截及真实投递状态沿用维护契约。浏览器已读不会取消邮件。邮件配置须包含全部必发事件，缺少时拒绝保存；驱动禁用时仍如实显示未发送。

授权沿用维护：管理读为 administrator/operator/support/viewer + `servers:read`，写为 administrator/operator + `servers:write`。用户不能访问管理列表或受众；inbox 只按当前账户或 token 的 Owner scope 返回自己的通知，委派实例仍通过逐实例接口按现有授权读取通知。
