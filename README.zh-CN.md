<a href="https://github.com/Ithildur/virtoka/releases"><img src="web/public/virtoka.svg" alt="Virtoka 标志" width="96" align="right"></a>

# Virtoka

[![Alpha](https://img.shields.io/badge/status-alpha-006bea)](https://github.com/Ithildur/virtoka/releases)
[![检查状态](https://github.com/Ithildur/virtoka/actions/workflows/check.yml/badge.svg?branch=main)](https://github.com/Ithildur/virtoka/actions/workflows/check.yml)
[![AGPLv3](https://img.shields.io/badge/license-AGPLv3-blue)](LICENSING.md)

[English](README.md) · **简体中文**

**虚拟服务，坚实根基。**

Virtoka 是一款可自行部署的 VPS 控制面板，统一管理 **Proxmox VE** 和**原生 QEMU/KVM**。运营方可以在同一个管理端开通实例、分配 IP 地址、管理备份和计量流量。客户通过独立的用户端管理自己的实例。

[发布版本](https://github.com/Ithildur/virtoka/releases) · [安装指南](docs/operations.md#panel-干净安装) · [API](docs/api.md) · [反馈问题](https://github.com/Ithildur/virtoka/issues)

## 为什么选择 Virtoka？

- **迁移后沿用原实例 ID。** 换宿主机时，客户权限、自动化系统使用的实例标识和用量历史都随实例保留。符合条件的 Linux 虚拟机还可以在 PVE 与原生 QEMU/KVM 之间冷迁移。
- **按套餐开放自助操作。** 你可以决定客户能否重装系统、打开控制台或管理备份。管理员可以在新标签页进入客户的用户界面，原管理端保持登录。
- **断连期间继续计量。** 宿主机在本地记录流量。Panel 恢复连接后，Node 从上次确认的位置继续上报。

## 如何安装？

> [!IMPORTANT]
> Virtoka 目前处于 Alpha 阶段。建议使用全新的数据库和独立测试宿主机，并将备份保存在测试环境之外。

每套部署运行**一个活动的 Panel**，每台宿主机安装**一个 Node**。Panel 使用 PostgreSQL 18 和 TimescaleDB。Node 主动连接 Panel，通过本机的 `pvesh` 或 libvirt 管理虚拟化资源。

1. 准备一台运行 Debian 12/13 或 Ubuntu 22.04/24.04 的机器部署 Panel。选择与架构匹配的[签名发布包](https://github.com/Ithildur/virtoka/releases)。自行构建请参阅[构建发布包](docs/operations.md#构建发布包)。
2. 从独立渠道获取发布公钥及其指纹，按[安装指南](docs/operations.md#panel-干净安装)校验压缩包、签名和包内文件。如果公钥保存在 `/root/release-trust.pem`，请在发布包解压目录中执行以下命令。

   ```sh
   sudo ./install.sh install --trust-key /root/release-trust.pem
   ```

3. 使用首个管理员账号登录，通过 SSH 或手动安装包[接入宿主机](docs/operations.md#host-enrollment)。PVE 集群的每个节点都需要单独接入。

[PVE 兼容性基线](docs/pve-compatibility.md)为 9.x。原生 QEMU/KVM 的 ARM64 支持仍处于实验阶段。宿主机和虚拟机的具体要求见[功能范围](docs/features.md)。

## 如何对接计费系统？

Virtoka 负责计量，定价和出账由你的计费系统处理。你可以参考 [HTTP API](docs/api.md) 和 [OpenAPI 规范](docs/openapi.json)对接实例开通、暂停和注销。使用 WHMCS 时，请按 [VirtFusion Direct Provisioning 接入指南](docs/api-automation.md#virtfusion-whmcs-direct-provisioning)安装必要的模块补丁并配置商品映射。

## 如何在本地检查源码？

准备好 [go.mod](go.mod) 和 [web/package.json](web/package.json) 指定版本的 Go 和 Bun，以及 GNU Make 和 [ShellCheck 0.12.0](scripts/release-tools.env)。构建前端需要 HeroUI Pro 授权，并在环境中设置有效的 `HEROUI_AUTH_TOKEN`。

```sh
git clone https://github.com/Ithildur/virtoka.git
cd virtoka
(cd web && bun install --frozen-lockfile)
make check
```

只开发后端时，在仓库根目录执行 `make backend-check` 即可。测试数据库的准备步骤见 [CI 工作流](.github/workflows/check.yml)。

## 需要帮助？

可以先查阅[运维手册](docs/operations.md)、[架构概览](docs/architecture.md)和[恢复指南](docs/recovery-matrix.md)。[反馈问题](https://github.com/Ithildur/virtoka/issues/new)时，请附上 Panel 与 Node 版本、宿主机类型和复现步骤，并从日志中移除凭据及客户数据。

## 许可证

Virtoka 默认采用 [GNU AGPL 第 3 版](LICENSE)，仅适用该版本。另行取得著作权人的 MIT 授权后，授权范围内的代码可按 [MIT 许可证](https://opensource.org/license/mit)使用。详见[双许可说明](LICENSING.md)。
