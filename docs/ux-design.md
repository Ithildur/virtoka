# UX 设计

## 使用场景

管理端面向日常运营、故障恢复和用量核对；用户端面向单个 Owner 的 VPS 自助操作。界面以宿主机和实例为核心，不展示内部 Source。

URL 是可导航状态的唯一所有者。页面、详情、tab、可分享 filter 和 pagination 必须能刷新、前进、后退和深链恢复；localStorage 不保存 Server/权限/任务事实。

## 导航与路径

管理端统一使用 `/admin` 前缀，一级导航为：

- 概览：`/admin/overview`
- 实例：`/admin/servers`
- 宿主机：`/admin/hosts`
- 镜像：`/admin/media`
- 任务：`/admin/tasks`
- 用户：`/admin/users`
- 用户组：`/admin/groups`
- 套餐：`/admin/plans`
- 备份计划：`/admin/backup-plans`
- 用量：`/admin/usage`
- 队列：`/admin/queue`
- 审计：`/admin/system/audit`
- 平台配置：`/admin/settings/platform`
- 邮件设置：`/admin/settings/mail`
- 系统维护：`/admin/settings/system`

“队列”展示保留期内进入通知 outbox 的事件及其投递状态，包括已经投递或失败的记录。
管理首页顶部在有问题时显示“有 X 个问题待处理”，点击进入 `/admin/tasks?tab=attention`。
其他页面不显示该横幅；任务列表和详情用“待处理”标签标识问题。

用户端一级路径为 `/overview`、`/servers`、`/usage`、`/notifications`、`/groups`、`/tasks` 和 `/account`。

用户组成员页使用 `/groups/{groupID}/members`，管理端使用 `/admin/groups/{groupID}/members`。

管理端详情沿用 `/admin` 命名空间，例如 `/admin/servers/{serverID}`、`/admin/hosts/{hostID}`、`/admin/media/images/{imageID}`、`/admin/tasks/{operationID}`、`/admin/users/{userID}`、`/admin/plans/{planID}` 和 `/admin/backup-plans/{planID}`。管理端周期详情位于实例的用量页，由 `tab=metrics&view=usage&cycle={cycleID}` 定位。用户端详情保持在对应资源路径下，例如 `/servers/{serverID}`、`/tasks/{operationID}` 和 `/usage/cycles/{cycleID}`。

HostID 使用平台自增 ID；Server 和 Operation 使用不可复用的平台 ID。内部 Source ID、PVE VMID、guest type 和 libvirt UUID 不能成为路由或普通列表身份。

## 概览

首屏是运营状态，不是营销页。优先顺序：

1. 需要决策的异常：uncertain Operation、usage incomplete、Host/update failure；
2. 当前容量与运行状态：Server、Host、并发 Operation；
3. 流量周期和 Meter backlog；
4. 最近高风险操作与 Audit。

每个数字都链接到带对应 filter 的目标列表。健康为零时不堆空卡片；无资源时给出当前角色可执行的首个动作。

## Servers

### 列表

固定比较列：

1. ID
2. Name
3. Host
4. Status
5. IP
6. CPU
7. Mem
8. Disk
9. Traffic
10. Owner
11. Created

管理端的 Host 显示 Host display name 并链接 `/admin/hosts/{hostID}`；用户端不暴露 Host 详情入口。Status 分别表达 lifecycle、administrative state、observed power/stale，不把三者压成含糊颜色。Traffic 显示当前 cycle bytes/额度与完整性，不拿瞬时 Mbps 当累计用量。

PVE template、Native base image 和 unclaimed backend object 不进入 Server 列表。它们分别属于 Media 或对应 Host 的后端清单。

筛选按 Host、Owner、Plan、kind、lifecycle 和 administrative/observed state；筛选栏在可用宽度内作为整体居中/对齐，不以零数据占位撑偏布局。

### 详情

实例详情使用以下一级 tab：

- 概览
- 统计
- 控制台
- 配置
- 网络与防火墙
- 存储
- 备份与恢复
- 权限
- 活动

指标与用量归入“统计”，磁盘与 CD/DVD 归入“存储”，任务与审计归入“活动”；具体视图通过 `view` 查询参数深链。用户端只显示 policy 允许且与任务相关的 tab 和视图，不显示 SSH address、backend ref、raw config 或 Host debug。

Host capability 决定 tab 和动作。不能执行的功能若对理解状态有价值则显示原因；完全不适用的功能不展示空壳。
CD/DVD 位于 Storage 内的独立视图。挂载选择器只显示当前套餐许可且在当前宿主机可用的 ISO；名称和版本用于区分内容，
不显示 Catalog ID、copy ID 或后端 volume ID。白名单收紧后仍保留弹出入口。

## Hosts

列表优先显示：Name、Profile、管理地址、Capacity、Servers、Control/Daemon/Meter health、Drain/Update state、Last seen。内部 Source ID 不显示。

详情显示节点资源、virtualization capability、后端清单、Server placement、Storage/Network、Operation、Meter backlog、clock 和 release slots。概况中的调度容量是虚拟机设置的首个分组，与计算、磁盘、网络和 KSM 共用一个表单；KSM 位于“计算与机型”中，可跟随全局、开启或关闭。正常观测不增加状态标签，只在不支持、同步失败或期望值尚未收敛时显示具体提示。Network inventory 首次进入页面读取一次，之后只由明确的手动刷新动作更新；其它健康/资源状态在页面可见时使用单一有界 polling/event source，隐藏或离开后停止。

Drain/remove 前显示阻塞资源的平台 ID：Server、reservation、active/uncertain Operation、DataTransfer 和未 ACK Meter outbox。不能只给一个“删除失败”toast。

### Enrollment

Host 默认接入是两个真实决策阶段：

1. 输入 address/port，探测并显示 host key fingerprint；管理员带外核对后确认。
2. 选择 Node profile，输入一次性 root password/private key，查看 upload、signature verification、install、dedicated-key hello 的逐阶段结果。

PVE Host 接入完成后可显示本地 `pvesh` 发现的其它在线节点。批量操作只创建对应的待接入 Host；不得复用首次凭据，每台 Host 仍须独立完成 SSH 指纹确认或手动配对。PVE cluster 名称、身份和 API 凭据不进入产品 UI。

没有入站 SSH 时，创建页选择手动安装；详情页直接提供架构、安装包下载、短时配对码和剩余时间。安装包
与配对码分开交付，配对码只显示一次。该路径不显示 SSH fingerprint 步骤，也不伪造管理地址或 maintenance
identity。

Bootstrap credential 永不回填。页面离开、失败或完成后清空；重试要求重新输入。host key 不匹配必须阻断，并链接到显式 host-key change 流程。

## Tasks

列表使用 Operation，而不是混合 PVE Job：Type、Resource、Actor、State、Phase、Host、Started、Duration、待处理标签。PVE UPID/libvirt ref 只在技术详情中出现。

点击行导航到当前区域的任务详情：管理端使用 `/admin/tasks/{operationID}`，用户端使用 `/tasks/{operationID}`。详情在独立页面展示：

- 输入摘要和资源/revision/Binding generation；
- phase、后端任务引用和脱敏 event；
- retry chain；
- cancel capability；
- uncertain evidence 与 resolve；
- 待处理原因和处理动作。

Retry 创建新 Operation；标记已处理只记录处理时间，原任务仍显示 failed。任务更新使用一个受鉴权 event stream 或列表级有界 polling，不为每行创建轮询器。

## Configuration

编辑器展示 typed current/desired/observed/revision。QEMU 的公共虚拟硬件只展示一次，Node driver 根据
宿主机 capability 缩窄选项；精确 machine ABI 和 Provider 调用不要求用户选择。LXC 和真正的
Provider 专有字段单独表达，不用通用 key/value 表。

保存分两步：

1. 获取 change plan，显示 before/after、live/reboot/stop requirement、reservation、capability 和 destructive 标记；
2. 确认同一 digest/current revision/Binding generation 后提交 Operation。

任一事实变化时在当前编辑层显示 `config_changed` 并保留输入，要求重新加载；不提供“强制覆盖”按钮。

Shutdown、Power Off、Reinstall、Destroy 使用文字明确的独立动作和相应确认，不依赖相似 icon。Hold 不使用电源图标。

## 套餐

Plan 管理 draft、publish、retire revision，按资源额度、性能限制、CD/DVD 和自助 policy 分区。
CD/DVD 关联稳定镜像名称，不关联内部 revision ID；未选择镜像时不能开启用户自助挂载。编辑已发布套餐创建新 revision，
并在提交前显示哪些 Server 将在何时生效。

Owner 只允许在 VM 没有未完成任务时立即转移，当前周期用量和额度随实例转移，不重置。套餐变更立即更新当期额度，保留已用流量和周期截止时间。

## 镜像与 CD/DVD

镜像目录分为系统镜像、CD/DVD 和镜像订阅。系统镜像只导入可启动磁盘，CD/DVD 只导入 ISO；
类型在创建稳定名称时确定，详情页不提供转换。列表展示名称、来源、状态和时间。支持手动导入和订阅导入，订阅页可单独同步、暂停或恢复手动添加的源。套餐从 CD/DVD 目录选择
允许挂载的稳定镜像，实例页再按当前宿主机可用副本缩小选择范围。

订阅镜像详情仅展示当前签名目录指定的 Revision，摘要和字节数直接显示。副本区是
完整目标表，统一展示存储、Provider、所属 Host 或共享属性、同步状态、核验时间和任务状态。多选同步和
删除只从表格 Action Bar 发起，逐项结果用 Toast 反馈，不增加结果弹窗。

## Usage

用户视图：本周期起止、入站/出站、计入方向、included/counted/overage 和结算状态。

管理员视图：

- 实例「统计 → 用量」展示周期列表、用量明细和历史调整；
- 周期详情展示结算状态和有权限查看的计量证据；
- Host Meter outbox backlog、sequence gap、clock/epoch 异常；
- PlanRevision、Owner interval 和 Binding history。

周期列表显示结算进度。用量明细和历史调整分别列出。

图表页面只展示 metrics trend。样本筛选位于顶部，按时间、Host、Server kind；不在图表旁重复一列具体 Host 卡片。Host 资源内容回到 Host 详情。

## Users

User 页面管理所有平台用户，包括首个管理员；资料、active/suspended/closed、MFA recovery、API tokens、用户组和 Server assignment 都集中在用户详情。PVE identity 不属于平台用户资料。

账户安全页允许用户维护有名称的 SSH 公钥。Linux PVE QEMU/Native 创建和重装可多选这些公钥；未选择、
PVE LXC 或 Windows 使用初始密码。重装可自行输入，留空随机生成；初始密码默认不过期。实例详情标为“初始密码”，允许当前 Owner 再次
查看，并明确提示 Guest 内修改后不会同步。

Suspend 确认会撤销 session/token 并阻止新自助操作，但不会暗中停止 Server、转移 Owner 或结束用量周期。Close 若有 current assignment 或未结算用量，在当前页面列出阻塞项。

## Notifications

管理端的 Queue 展示通知事件及投递状态；列表有 retention/page 上限。Task 的处理标记保留执行结果和 Audit，重试失败作为新任务单独处理。

邮件和 Webhook 是平台通知通道，归入 Platform Configuration。邮件强制事件不进入可选项；界面只允许配置可关闭的通知。Host defaults 与 Network policy 同属 Platform Configuration；运行状态和数据留存归入 System Maintenance。

## 表单、错误与异步状态

- 字段错误贴近字段，表单级错误在 modal/drawer/page 当前可见层级；
- overlay 内错误不能被放到 overlay 后面的全局 toast；
- recoverable error 保留输入；
- mutation 提交后原位显示 OperationID、阶段和下一步；
- 后台刷新保留最后可信内容并标记 stale/refreshing，不反复清空成 skeleton；
- 区分 zero、unknown、unavailable、redacted 和 not-applicable；
- destructive modal 关闭后焦点回到触发控件；
- hover 不是语言切换、菜单或关键动作的唯一入口。

## 响应式与视觉规则

- 运维页面使用克制、密集、可扫描的层级，不使用 marketing hero 或大面积无信息卡片；
- 页面主区域利用宽屏，但限制长文本阅读宽度；表格列用稳定宽度、优先级和横向滚动，不在 2560px 留下人为 max-width 大空白；
- 移动端把次要列收进详情/行菜单，保持名称、状态和主动作顺序；
- 导航、按钮、segment、tab 使用同一 typography scale，避免局部放大的不协调字体；
- 语言选择是单一触发按钮，hover/focus/click 向上弹出其它语言列表，当前语言不再以并排按钮重复；
- 空状态只说明当前事实和下一个合法动作；
- visible focus、键盘顺序、accessible name 和 reduced motion 是基础契约。

任何视觉实现完成后必须实际渲染移动、桌面和 2560×1440 三个视口，检查空白、遮挡、溢出、层级、对齐、长内容、错误和焦点；源码或编译通过不能替代视觉验证。
