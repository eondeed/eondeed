# 现行证据包与独立核验

[规范索引](../README.md) · [协议规格 §§16–17](../02-协议规格-v1.1.md) · 交易格式 1

以 WR-001 为例，审计委托应明确网络、资产 ID、截止高度 H、核查事项及可信来源。业务编号可能重复，链 ID 也可能相同。先独立确认创世哈希、验证者配置和双签阈值。审计结果应注明时间范围，例如“截至 H，转让已确认，链上持有人为 B”。若还要确认是否提货，须另取仓库放货和签收记录。

## 先分开收集材料

| 材料 | 取得方式 | 可以回答的问题 |
|---|---|---|
| 原件、附件、盐与资料包 | 查机构档案并取得获授权的包，保留原始格式 | 规范化后是否与承诺一致，附件内容是否与清单一致 |
| 审计证据包 | `asset audit ID --height H --out …` | 已签交易的授权、先后位置、版本及重建结果能否与包内区块头和末态相符 |
| H 的状态证明 | `proof get --asset ID --height H` | 按资产键取出的记录能否连到指定状态根 |
| 受信的区块头和参数 | 由另行核对创世、验证区块与确认凭据的节点提供，或采用经鉴别的历史档案 | 这些根和交易位置是否属于所要核查的已确认链 |

资料承诺绑定资产 ID、盐及规范化资料，资产 ID 的派生包含链 ID，附件的摘要写在资料清单。重排 JSON 排版后仍可能得到同一承诺，应另留原始文件。带附件时打开加密资料包，按序检查名称、内容和摘要。明文导出与证明能核对清单，单靠清单无法复核缺失的文件内容。

## 复核流程

安装本仓库 `rwa`，在受控空目录运行。预先设定 `SOURCE` 为取证节点 RPC、`OTHER` 为独立复核节点 RPC、`ID` 为资产 ID、`H` 为已确认截止高度。`ROOT` 应来自独立可信的该高度区块头，格式为 96 位十六进制。`PKG` 指向包含审计账户授权的资料包，`auditor` 为本地账户名。命令不提交交易。

```bash
umask 077
rwa --rpc "$SOURCE" --json asset audit "$ID" --height "$H" --out audit.json
rwa --rpc "$SOURCE" proof get --asset "$ID" --height "$H" --out state.json
rwa --rpc "$SOURCE" doc verify --package "$PKG" --as auditor --height "$H" --out plain.json
```

没有授权时请现有授权人复核收件地址、审批并另行交付获授权的副本。原包保留不变。`plain.json` 含敏感资料和盐，按需生成，严禁放进公共工单或代码仓库。对有附件的包，如需提取文件供独立复核，给上述 `doc verify --package` 命令加 `--files-dir` 和专用目录。

离线主机上用事先取得的可信根验证。复核人员应检查输出的资产 ID、链 ID、证明高度与委托一致，必要时另行核对创世文件和签发时的阈值。

```bash
rwa proof verify --file state.json --root "$ROOT"
rwa doc verify --plain plain.json --proof state.json --root "$ROOT"
rwa --json asset audit --file audit.json --height "$H" --root "$ROOT"
```

联网后再单独做一次逐头比对。此时省略 `--root`，否则客户端只走指定根的分支。

```bash
rwa --rpc "$OTHER" --json asset audit --file audit.json --height "$H"
```

### 怎样判读 `checks`

| 方法 | `state_root_source` / `step_headers` | 信任范围 |
|---|---|---|
| 在库中单独调用 `audit.Verify` | 无 CLI 来源标志 | 包内自洽。不能从自带的区块头推出它属于目标网络 |
| 直接从节点取包 | `node` / `same_node_as_evidence` | 使用取证节点给出的头。再从原节点查一次仍只有一个来源 |
| 指定 `--root` | `flag` / `not_checked` | 核对截止状态根，各步历史头未另核。根若从同一包复制，只能做一致性自检 |
| 读文件并向节点核头 | `node` / `compared_with_node` | 按高度比对各锚点的块 ID。独立程度取决于选用的节点和上游数据源 |

核对 `valid`、`signatures_and_tiers`、`final_state_matches`、`final_height` 及 `steps`。每一步用登记公钥核发送者地址、签名集合和正文，按序用 WID 的包含证明连到交易根。重建的持有人、状态、版本和资料承诺须与截止状态一致。CLI 不会替审计人查验机构印章或独立重建整条共识链。

## 版本为何不同

| 案例 | 确认后的仓单序列 | 步数与末版本 |
|---|---|---|
| [M2 验收脚本](../../scripts/m2_e2e.sh) | 签给 Alice → 转给 Bob → Bob 核销 | 3 步，版本 2 |
| [TestVerifyBundle](../../internal/audit/audit_test.go) | 签给 Bob → 转给 Carol → 转回 Bob → Bob 核销 | 4 步，版本 3 |
| WR-001 截止于签发块，后续动作在更高块 | 签给 W | 1 步，版本 0，当时有效 |

签发创建版本 0，以后每次转移或核销加 1。支付、追加资料授权和离线核验均不改变版本。高度查询返回整块执行后的状态，同块多步要用交易下标还原先后。历史截止于 H 的通过结论不自动延伸到今天。

## 异常如何写进结论

- **字段、盐、密文或附件不一致**。保留原样副本与读取错误，将对应资料结论标记为未通过。单独列出仍通过的签名与区块检查。密文打不开时还需区分未授权或密钥不可用。
- **缺少授权、盐或原件**。记录缺项。只有资料承诺不能恢复资料。仅有授权包可以核对包内材料，缺原始入库单时不能确认其与仓库留档一致。
- **缺步、错高度、签名等级错、证明错或外部根不符**。拒绝出具完整历史通过结论，核对网络和截止条件后重新取证。两份冲突的签名即便都有效，仍需可信区块顺序判定哪笔生效。
- **只有同节点来源**。报告写明“仅比对所给节点视图”。交付前再用独立来源核头。证据包外另附网络指纹、节点来源、工具版本、取证时间、H 及块 ID、状态根来源、检查输出、缺项和复核人。

回归用例为 `go test ./internal/audit ./cmd/rwa -run 'TestVerifyBundle|TestVerifyRejects|TestAuditHonorsFlags'`。面向规则变更和历史配置的额外留存要求见[跨版本审计草案](../drafts/audit-history.md)。
