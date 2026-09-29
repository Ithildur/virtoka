# 容量与性能验收

本页定义单 active Panel 的参考容量和验收方法。参考环境使用 PostgreSQL 18 和 TimescaleDB。Node Meter 的 SQLite 存储按宿主机独立核算。

## 参考拓扑

- 100,000 张纳入计量的活动 NIC；
- 每台 Host 最多 500 张活动 NIC，对应 200 台 Host；
- 每张 NIC 每 5 分钟产生一条 Panel Usage record，即正常峰值 20,000 records/min、每天 28,800,000 rows；
- Host 断线后的重放按真实 Host 批次并发，不把 100,000 张 NIC 串成一个全局队列；
- Panel 只有一个进程内业务写事务协调器；PostgreSQL 读请求和 Timescale background job 继续并发。

这只是数据库与调度目标。实际可管理的 VM 数还受 Panel CPU/内存、PostgreSQL IOPS、Node control 网络、Host API 响应和通知吞吐影响。

## 混合负载

管理端全局搜索使用 PostgreSQL 自带的 `pg_trgm` 扩展检索实例、主 IP 和含数字的任务或资源标识。用量列表按实例名称搜索时复用实例索引。短于三个字符的查询、跨字段短语和翻译标签保留完整匹配，耗时会随可见记录数增加。

任务文本只在任务结束后写入 GIN 索引，活跃任务使用调度和执行状态索引。评估写入容量时应同时计入任务完成和资源登记产生的索引写入与 WAL。

Host 库存、指标快照、用量入账和配额同步共用一个批量写入入口。同一时刻至多有一个此类事务排队或持有业务写锁，其他 Host 可以并发读取和采集。交互写入可在两个批次之间执行。一次用量拉取中的原始记录、来源最新计数、账期投影与 ACK 仍在同一事务提交。

PVE 库存按 Host 核对采集前后的 Binding，只更新身份未变的实例。`backend_inventory` 和 `observed_servers` 的 `fillfactor` 为 45，以更多初始表空间换取整批刷新时的页内更新。可用 PostgreSQL 的 `n_tup_hot_upd` 与 `n_tup_upd` 增量核对实际效果。

PVE 计量同步按 Host 比对活动来源。仅在最近一分钟内有当前 Binding 的有效库存观测，且运行状态、配置修订、来源与配额计划均符合上次核对结果时，Panel 才复用映射核对结果。首次同步、观测过期或映射变化需要调用 Node 重新核对。Node 继续独立采样和检查接口身份。

## 数据分层

### 指标

`metric_samples` 使用一小时 chunk，六小时后转为 Timescale columnstore，原始样本保留 24 小时。小时和日数据由 continuous aggregate 生成，分别保留 90 天与 730 天。指标可丢弃，任何指标失败都不得改变 Usage Ledger。

全局指标采集以一分钟为正常 cadence。需要更高刷新率的单实例实时页面应使用有界的按需通道，不能把全平台永久采样率提高到 15 秒。

### 用量

`usage_records` 使用一小时 chunk，两天后转为 columnstore。Panel 默认保留 35 天原始记录。归档时生成带 sequence 范围、completeness 与 SHA-256 的汇总，并保存下一日所需的绝对 counter anchor。

保留期从用量发生的 UTC 时间桶起算。小时汇总保留 90 天，日汇总保留七年。归档时已经超过 90 天的完整小时不再写入小时汇总。账期保留天数单独配置。

每轮按 UTC 日期和来源选取最多 1,024 个来源日，每批最多 128 个。小时和日汇总、计数器锚点及对应审计在同一事务提交，批次之间释放写入权限。

TimescaleDB 不为 Usage 配置固定日期清理策略。只有全部来源日已有汇总，且未结算周期、计量缺口和异常来源不再依赖该时间段的原始读数时，应用才推进全局安全水位并调用 `drop_chunks`。异常结束的计量源保留终止原因，相关周期结算后不再单独阻止原始记录回收。过期日汇总须早于最早原始记录所在的 UTC 日，且没有账期区间引用，才可删除。精确边界、周期 interval、line item、adjustment 与审计按各自保留策略保存。

### Node 本地计量

每台 Host 的 Meter SQLite 保存 checkpoint、1 分钟历史和压缩记录块。未确认记录数按序列统计，占用按仍有待确认记录的整块压缩字节统计。按 500 张 NIC 计算，72 小时断联会产生 216,000 条常规五分钟记录，另加 lifecycle/boundary 与编码开销。未 ACK 连续前缀不得因容量压力被覆盖；达到 Node 明确容量阈值时停止该 Host 的新 provision，并报告计量不完整风险。

## 运行指标边界

Panel 的 loopback Prometheus endpoint 输出 API 延迟、Operation backlog/age、durable scheduler lag、Node
control/RPC、Meter backlog/ACK lag 和通知 Outbox。它们直接来自请求边界、Node control registry 或现有
durable state，不建立第二套监控状态。

PostgreSQL/TimescaleDB/schema version、database size/增长率、connection、hypertable/chunk、continuous
aggregate/columnstore/retention job、慢查询、锁等待、checkpoint/WAL、磁盘和备份吞吐由数据库及主机 exporter
采集。Panel 不重复包装这些基础设施指标，也不按数据库文件大小或表行数设置产品硬上限；应用只对自己拥有的
retention 安全水位负责。

## 参考验收

容量验收必须连接真实 PostgreSQL 与 TimescaleDB，并使用产品 migration 与 Store 查询。

参考验收使用 100,000 张 NIC、每 Host 500 张，至少执行：

- source-start baseline 与一轮完整五分钟 Usage 批次；
- 200 个 Host 的并发突发摄取；
- 一轮 100,000 Server 指标快照，分别记录独立写入和与五分钟用量批次同时写入的耗时；
- 在混合负载期间记录小事务的排队及提交延迟，分别测量配额变更和相同状态重放；
- raw metric 与 Host Usage 范围查询；
- 35 天外来源日汇总与安全 `drop_chunks`；
- Timescale job、连接池、chunk、数据库大小和查询延迟报告。

验收条件：一轮 Usage 和指标写入都在下一 cadence 前完成；p95 查询不超过 2 秒；没有 sequence/ACK、checksum、完整性或 schema 错误；Timescale job 无失败/过期；实测 retention 吞吐折算后必须持续高于每天新增 100,000 个来源日。

参考环境使用 Linux，至少配备 8 个逻辑 CPU、16 GiB 内存和 70 GiB 可用空间。验收报告记录企业级 NVMe 与备份吞吐实测结果，以及硬件、PostgreSQL 配置、TimescaleDB 和发布版本。

## 备份与恢复门禁

容量验收还必须在接近参考工作集的数据上单独完成：

- `pg_dump -Fc` 备份与 age 加密；
- 空 staging database 的 TimescaleDB `pre_restore`/`post_restore`；
- manifest、成员 digest、PostgreSQL major、TimescaleDB、schema、Release 与 keyring 核对；
- staging/production database rename、readiness 和失败回滚；
- 恢复后 Usage ACK 不越过缺口，terminal Operation 不重放。

备份恢复通过和容量写入通过是两个独立结论，不能用其中一个替代另一个。

## Go / No-Go

只有参考验收、备份恢复演练和长时间运行监控都通过，才可声明该部署达到 100,000 NIC 参考容量。
