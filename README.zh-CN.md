# EonDeed 恒契链

**复旦大学 · 分布式系统（SOFT620028） · 学号 25263050046 · 姓名 陶莉**

[![Go](https://img.shields.io/github/go-mod/go-version/eondeed/eondeed)](go.mod) [![Protocol v1.1](https://img.shields.io/badge/protocol-v1.1-23558A)](docs/02-协议规格-v1.1.md) [![EonDeed testnet](https://img.shields.io/badge/network-testnet-23558A)](https://explorer.eondeed.com)

[English](README.md) · [接入文档](https://docs.eondeed.com/zh/) · [官网](https://www.eondeed.com) · [区块浏览器](https://explorer.eondeed.com) · [TypeScript SDK](https://github.com/eondeed/sdk)

恒契链以电子仓单为首个场景，目标是支持多种现实世界资产（RWA）的独立公链。测试链支持账户登记、付款、签发、转让和核销。每笔交易使用 ML-DSA-44，账户登记和双签等级仓单另需 SLH-DSA-SHA2-128s。仓单双签的默认门槛为存证 3,650 天。

## 协议与设计

- 项目概览见[文档索引](docs/README.md)、[技术白皮书](docs/whitepaper.md)、[路线图](docs/roadmap.md)与[版本记录](docs/releases.md)。
- 现行实现见[系统架构](docs/core/architecture.md)、[一致性测试](docs/core/conformance.md)和[独立核验](docs/core/evidence.md)。链上核销后仍需单独核实实物交付。
- [通用资产模型](docs/drafts/asset-model.md)、[可配置规则](docs/drafts/asset-policies.md)与[主网准备条件](docs/mainnet/readiness.md)供研发和机构评审。提案尚未在测试链激活。

应用接入测试网时，请参考[接入文档](https://docs.eondeed.com/zh/)和 [TypeScript SDK](https://github.com/eondeed/sdk)。可以在官网[领取测试币](https://www.eondeed.com/faucet)，然后在[区块浏览器](https://explorer.eondeed.com)查询交易。测试币没有实际价值。

## 相关仓库

| 仓库 | 内容 |
|---|---|
| 这里 | 节点 `rwad`、命令行钱包 `rwa`、压测 `rwabench`、浏览器后端 `rwascan`、发测试币的 `rwafaucet`、本地测试脚本 |
| [docs](https://github.com/eondeed/docs) | 中英文接入、接口参考与运维指南 |
| [explorer](https://github.com/eondeed/explorer) | 区块浏览器 [explorer.eondeed.com](https://explorer.eondeed.com) |
| [wallet](https://github.com/eondeed/wallet) | 桌面钱包，它的后台直接使用这里的代码 |
| [web-kit](https://github.com/eondeed/web-kit) | 区块浏览器和钱包共用的组件和文字 |
| [sdk](https://github.com/eondeed/sdk) | TypeScript SDK，查询、签名、发交易，公开给第三方使用 |

协议见 [docs/02-协议规格-v1.1.md](docs/02-协议规格-v1.1.md)，目录说明和开发记录见 [docs/03-开发方案.md](docs/03-开发方案.md)。

## 本地开发

在仓库根目录运行下面的命令。Go 版本见 [go.mod](go.mod)。端到端测试使用 Bash 和 OpenSSL。

```bash
go build -o bin/ ./cmd/...
go test ./...
bash scripts/m1_e2e.sh
```

`m1_e2e.sh` 创建一次性账户，启动本地节点，测试登记、转账、查询与重放。脚本退出时会清理临时数据。
运行 `bash scripts/m2_e2e.sh` 可以测试仓单业务。多节点测试 `bash scripts/m3_e2e.sh` 还需要 Docker 和 Docker Compose。

请使用独立的测试账户。不要把本地生成的密钥、口令或节点数据提交到 Git。

## 改了协议以后

钱包和 SDK 都要跟上：

1. 重新生成 SDK 的对照数据，把 `internal/sdkvectors/testdata/vectors.json` 复制到 SDK 仓库的 `test/vectors.json`，改到那边的测试通过：

   ```bash
   go test ./internal/sdkvectors -update
   ```

2. 在 SDK 仓库运行 `pnpm pack`，把生成的安装包路径传给链仓库里的脚本。脚本需要 Node.js 22 或更高版本，会启动本地节点，用命令行钱包交叉检验 SDK。

   ```bash
   scripts/sdk_e2e.sh /path/to/sdk.tgz
   ```

3. 在 wallet 仓库把 `chain/` 更新到新的提交。仓单模板 `internal/doctemplate/templates.json` 有改动的话，那边的 `src/templates.json` 要一起换。
