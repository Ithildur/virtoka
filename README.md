<a href="https://github.com/Ithildur/virtoka/releases"><img src="web/public/virtoka.svg" alt="Virtoka logo" width="96" align="right"></a>

# Virtoka

[![Alpha](https://img.shields.io/badge/status-alpha-006bea)](https://github.com/Ithildur/virtoka/releases)
[![Checks](https://github.com/Ithildur/virtoka/actions/workflows/check.yml/badge.svg?branch=main)](https://github.com/Ithildur/virtoka/actions/workflows/check.yml)
[![AGPLv3](https://img.shields.io/badge/license-AGPLv3-blue)](LICENSING.md)

**English** · [简体中文](README.zh-CN.md)

**Virtual servers. Solid ground.**

Virtoka is a self-hosted VPS control panel for **Proxmox VE** and **native QEMU/KVM**. You can provision servers, assign IP addresses, manage backups and meter traffic across both platforms. Customers get a separate portal where they can manage their own servers.

[Releases](https://github.com/Ithildur/virtoka/releases) · [Installation guide](docs/operations.md#panel-干净安装) · [API](docs/api.md) · [Report a bug](https://github.com/Ithildur/virtoka/issues)

## Why Virtoka?

- **Keep the same server ID when a VM moves.** Customer access, automation and usage history follow the server across hosts. Eligible Linux VMs can also move between PVE and native QEMU/KVM by cold migration.
- **Decide what customers can do.** Plans control actions such as reinstalling an OS, opening a console and managing backups. Administrators can open a customer's portal in a separate tab without leaving the admin panel.
- **Keep metering through outages.** Each host records traffic locally while disconnected. When the Panel comes back, the Node resumes delivery from the last acknowledged record.

## How do I install it?

> [!IMPORTANT]
> Virtoka is in alpha. Start with a fresh database and a test host. Keep backups outside the test environment.

A deployment has **one active Panel** and **one Node per host**. The Panel uses PostgreSQL 18 with TimescaleDB. Each Node connects back to the Panel and manages its local hypervisor through `pvesh` or libvirt.

1. Prepare a Debian 12/13 or Ubuntu 22.04/24.04 machine for the Panel. Choose a signed [release bundle](https://github.com/Ithildur/virtoka/releases) for your architecture. If you're building your own, follow the [release guide](docs/operations.md#构建发布包).
2. Obtain the release public key and its fingerprint through an independent channel. [Verify the archive, signature and artifacts](docs/operations.md#panel-干净安装). If you saved the trusted key at `/root/release-trust.pem`, run the following command from the extracted bundle.

   ```sh
   sudo ./install.sh install --trust-key /root/release-trust.pem
   ```

3. Sign in as the first administrator and [enroll a host](docs/operations.md#host-enrollment). Use SSH or generate a manual installation package. Enroll each PVE cluster member separately.

The [PVE compatibility baseline](docs/pve-compatibility.md) is 9.x. Native ARM64 support is experimental. See the [feature matrix](docs/features.md) for host and guest requirements.

## Can I connect my billing system?

Yes. Virtoka tracks usage, while your billing system sets prices and issues invoices. Use the [HTTP API](docs/api.md) and [OpenAPI specification](docs/openapi.json) to provision, suspend and terminate servers. For WHMCS, see the [VirtFusion Direct Provisioning guide](docs/api-automation.md#virtfusion-whmcs-direct-provisioning) for the required module patch and product mapping.

## How do I check a source checkout?

Use the Go and Bun versions in [go.mod](go.mod) and [web/package.json](web/package.json), plus GNU Make and [ShellCheck 0.12.0](scripts/release-tools.env). Building the web portal requires a HeroUI Pro license and a valid `HEROUI_AUTH_TOKEN` in your environment.

```sh
git clone https://github.com/Ithildur/virtoka.git
cd virtoka
(cd web && bun install --frozen-lockfile)
make check
```

For backend development alone, run `make backend-check` from the repository root. The [CI workflow](.github/workflows/check.yml) shows how to provision the test database.

## Need help?

The [operations guide](docs/operations.md), [architecture overview](docs/architecture.md) and [recovery guide](docs/recovery-matrix.md) are currently in Chinese. When [reporting a bug](https://github.com/Ithildur/virtoka/issues/new), include the Panel and Node versions, host type and steps to reproduce. Remove credentials and customer data from logs.

## License

Virtoka is available under the [GNU AGPL version 3 only](LICENSE). If you obtain a separate MIT license grant from the copyright holder, the [MIT License](https://opensource.org/license/mit) applies to the code covered by that grant. See [licensing options](LICENSING.md) for details.
