# EonDeed 恒契链

登记仓单的区块链。每笔交易都带后量子签名：ML-DSA-44，长期仓单再加一个 SLH-DSA-SHA2-128s。

这里维护链和后端。[官网](https://www.eondeed.com) 提供项目介绍和测试币领取入口。下表列出相关的开源仓库。

| 仓库 | 内容 |
|---|---|
| 这里 | 节点 `rwad`、命令行钱包 `rwa`、压测 `rwabench`、浏览器后端 `rwascan`、发测试币的 `rwafaucet`、本地测试脚本 |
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

2. 用真实节点检验新的 SDK（先在 SDK 仓库运行 `pnpm pack`）：

   ```bash
   scripts/sdk_e2e.sh <SDK 的 .tgz>
   ```

3. 在 wallet 仓库把 `chain/` 更新到新的提交。仓单模板 `internal/doctemplate/templates.json` 有改动的话，那边的 `src/templates.json` 要一起换。
