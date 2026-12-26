# 版本变更与迁移索引

[规范索引](README.md) · 最近核查 2026-12-26 · 面向节点、钱包、SDK 和查询服务维护者

接入前同时记录网络身份、二进制构建、SDK 包版本、查询服务版本和所查高度。下面的短提交号用于定位核查样本。实际服务的构建版本须另行确认。

## 本次基线

| 组件 | 证据 | 能确认的范围 |
|---|---|---|
| [节点、CLI 与查询服务](https://github.com/eondeed/eondeed/tree/9a7ff1b) | 公开源码 9a7ff1b | [协议规格](02-协议规格-v1.1.md)与[实现检查](core/conformance.md)采用此版本。此次文档发布不改变节点行为 |
| [协议文档](README.md) | 规格 v1.1，交易格式 1 | 通用资产、配置规则和主网机制为研发草案，未在此版节点启用 |
| [TypeScript SDK](https://github.com/eondeed/sdk) | [npm 0.1.1](https://www.npmjs.com/package/@eondeed/sdk/v/0.1.1)，代码参照 7ad120b | 教程、类型页和本次互操作测试按 0.1.1 发布包。省略压缩包运行 `scripts/sdk_e2e.sh` 时脚本仍取 0.1.0 |
| [桌面钱包](https://github.com/eondeed/wallet) | 代码参照 0855e4a | 内嵌链代码需独立更新。安装包具体包含哪些变更须核对其构建清单 |
| [浏览器](https://github.com/eondeed/explorer) | 代码参照 6f5bdc0 | 前端与 `rwascan` 分开发版。界面是否正确提示索引未就绪要单独验收 |
| [文档站](https://github.com/eondeed/docs) | [双语文档 2833b81](https://github.com/eondeed/docs/commit/2833b81dabc95182d20c37b2721d64b9e41e3d8f) | 依赖锁定 SDK 0.1.1，正文与生成页需一同构建 |
| 公开演示测试网 | 2026-12-26 UTC 只读抽查 | 可验证当时的返回，不知道线上二进制提交、完整升级历史和各节点是否同版 |

### 网络抽查如何复核

通过 [JSON-RPC](https://rpc.eondeed.com) 请求 `chain_params`、`chain_status`，并从 [HTTP summary](https://api.eondeed.com/api/v1/summary) 交叉检查。此次链 ID 均为 `eondeed-testnet-1`。参数为 4 个验证者、10,000 ms 目标间隔、3,650 天双签门槛、2,097,152 字节区块交易上限、16,384 字节单笔上限。基础费 1,000，登记另加 10,000，每块奖励 1,000,000 最小单位。

当时 `chain_params` 只给出 `chain_id`、`validators` 和 `params`。`chain_status` 高度 15,707、HTTP 摘要高度 15,705 时报告相同的创世哈希。请求时间不同，不能据此计算索引延迟。以下值仅用于辨认这次样本，新接入须从可信来源另行取得当前指纹。

```text
672e0162d1ec3b33596a41395a48de595bbbc2a9486334e001a197d3b308d31866cb1ca1eaa9829467139070dba9f560
```

## 适配差异

| 遇到的差异 | 影响与操作 | 回归入口 |
|---|---|---|
| 原方案 v1.0 与规格 v1.1 | 资产 ID 派生、等级、费用与共识规则按[规格 §18](02-协议规格-v1.1.md)逐项对读。没有从原方案网络自动迁移的承诺 | [一致性测试](core/conformance.md) |
| 参数缺少创世哈希 | SDK 0.1.1 的 `NodeClient.params()` 会从 `chain_status` 补取。连接时显式传入可信 `genesisHash`。旧 CLI 记录缺指纹时先确认原网络 | 核对 SDK 包 `dist/node.js`、`dist/chain.js` 与规格 §16.5 |
| 账户同高快照 | 9a7ff1b 的 `account_get` 返回账户高度，缺少 `block_id`。查询服务另查区块核对计数。`indexed=false` 时计数不得当作零。若需同一快照的证明，请用指定高度的可信区块头和账户证明。 | `internal/scan.TestAccountCountsAtNodeHeight`、`TestAccountAt` |
| 查询仓单历史高度 | 9a7ff1b 在请求高度截取路径，并核对资产内容及变更块。`indexed=false` 时 `steps` 为空。回退到指定高度的节点证明，不能用最新路径补齐历史 | `TestAssetAtHeight`、`TestAssetWhenIndexBehind`、`TestAssetWhenNodeSwitchedChain` |
| SDK 声明与 HTTP 结果 | 0.1.1 的 `NodeAccount` 不含 `block_id`，`AccountDetail` 不含 `indexed`。HTTP 摘要中的 `indexed` 是高度，详情中则为布尔值。读取原始响应时先做类型校验，未核实时保留未知 | 双语类型页、HTTP 页和 `scripts/reference.mjs` |
| 曾提交但未收到确定回执 | 先按交易 ID 查链和本地记录。`rwa tx resend ID` 只重发原字节。旧记录仅在确认同一网络后才用 `--same-chain`。`--new` 表示另起业务，不能用来重试未知结果 | `cmd/rwa.TestResendReportsConfirmed`、`TestResendIssueOpensPackage` 与[开发记录 §12](03-开发方案.md) |
| 带附件的资料包 | 无附件格式 1 与有附件格式 2 分开存档。接收方需具备打开对应版本的能力。保留原包，在副本上演练 | [审计与证据](core/evidence.md)、`internal/material.TestFilesRoundTrip` |

## 升级与回退清单

1. **升级前**存下创世文件、程序版本和构建标识、可信高度及块 ID、状态根、未决交易原字节、资料包和索引游标。限制这些档案的访问。确认哪些字段只是新增，哪些会改变签名、状态或共识。
2. **先演练**。用隔离跟随节点从同一历史重放，比较升级前后相同高度的根、已核销和未核销样例、索引、支付与重发结果。对比查询服务配老节点和新节点时的缺字段表现。未经验证的混合版本不做滚动切换。
3. **恢复时**先确认链身份和最后可信区块。索引可重建，验证者签名记录不能用旧数据库直接代替。保留唯一签名实例。回退前验证旧程序能读当前数据。若已确认旧版无法解释的新块，停止旧版写入，按升级事件处理。
4. **切网或重置**。链 ID 相同仍需核对创世哈希、已知块和服务重置事件。隔离旧网缓存与未决记录，重新建立游标。旧证明和外部可信头一起归档，禁止跨网络自动重发。
5. **发布后**逐个核对真实端点、客户端和前端。变更记录至少附生效网络和高度、提交与构建摘要、最低兼容版本、迁移或回退限制、联调样本和复核者。只有获得部署证据后才在上表标为已上线。

未来的交易版本切换、历史兼容和治理批准见[升级草案](drafts/upgrades.md)。运行练习见独立文档站的网络、节点和恢复章节。
