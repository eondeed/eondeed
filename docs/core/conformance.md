# 实现一致性与测试样例

[规范索引](../README.md) · [协议规格 v1.1](../02-协议规格-v1.1.md) · 交易格式 1

接入实现应先在固定输入上比对字节，再在独立测试链上比对状态与证明。通过解码测试只说明能读懂交易，发送者有无权限、余额是否足够、交易是否已确认要分别检查。

## 固定输入和期望输出

以本仓库的 [vectors.json](../../internal/sdkvectors/testdata/vectors.json) 和[生成测试](../../internal/sdkvectors/vectors_test.go)为基准。文件包含公开测试密钥，只能用于隔离测试。2026-12-26 的样本有 87 个交易向量，其中前 8 个含完整 `raw`，另有 31 个应拒绝的编码。向量彼此独立，无需依次上链。

| 样例 `name` | 账户下标与 Nonce | 完整字节数 | 费用，最小单位 | 比对重点 |
|---|---|---:|---:|---|
| register | 0 / 0 | 12,895 | 23,895 | 双签和登记附加费 |
| pay | 0 / 1 | 2,552 | 3,552 | 1,500,000 单位，单签 |
| issue single | 0 / 2 | 2,600 | 3,600 | 必须派生同一资产 ID |
| issue dual | 0 / 3 | 10,461 | 11,461 | 第二个签名及封装开销 |
| transfer single / dual | 1 / 1 或 2 | 2,598 / 10,459 | 3,598 / 11,459 | 读取原等级与期望版本 |
| redeem single / dual | 2 / 1 或 2 | 2,548 / 10,409 | 3,548 / 11,409 | 两种终态交易 |

这组链 ID 为 `rwa-lab-1`，基础费用 1,000，登记另加 10,000，小费 0。长度随整数和链 ID 的编码改变。按[规格 §1](../02-协议规格-v1.1.md)限定的确定性 CBOR 子集编码，可参考 [RFC 8949 §4.2](https://www.rfc-editor.org/rfc/rfc8949.html#section-4.2)。先编码载荷，再将其作为字节串放入七项正文，按固定签名长度迭代手续费，直至正文内的值与计算结果一致。`sign_bytes` 是签名输入，`txid` 绑定正文，`wid` 绑定已签字节。数值字符串用无损整数读取。

### 用发布包复核

在可解析 `@eondeed/sdk@0.1.1` 的空测试项目中，将下面代码保存为 `vectors.mjs`。运行 `node vectors.mjs /path/to/internal/sdkvectors/testdata/vectors.json`，将路径替换为本机文件。它不发送交易。先逐字节重建 PAY，再检查所有自带原始字节的样例和全部反例。

```js
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { Account, decodeTx, signTx } from "@eondeed/sdk";

const v = JSON.parse(readFileSync(process.argv[2], "utf8"));
const x = v.txs.find(t => t.name === "pay");
const a = v.accounts[x.account];
const bytes = s => Uint8Array.from(Buffer.from(s, "hex"));
const sender = Account.fromSecrets({
  mldsaSeed: bytes(a.mldsa_seed), slhdsaPrivate: bytes(a.slhdsa_private),
  mlkemSeed: bytes(a.mlkem_seed)
});
assert.equal(sender.address, a.address);
const tx = signTx(sender, {
  chainId: x.chain_id, nonce: BigInt(x.nonce),
  payload: { type: "PAY", to: x.op.to, amount: BigInt(x.op.amount) }
}, { baseFee: BigInt(x.base_fee), registerFee: BigInt(x.register_fee) });
assert.equal(tx.raw, x.raw);
for (const t of v.txs.filter(t => t.raw)) {
  const decoded = decodeTx(t.raw);
  assert.equal(decoded.txid, t.txid);
  assert.equal(decoded.wid, t.wid);
  assert.equal(decoded.fee, BigInt(t.fee));
  assert.equal(t.raw.length / 2, t.size);
  if (t.asset_id) assert.equal(decoded.assetId, t.asset_id);
}
for (const t of v.bad_txs) assert.throws(() => decodeTx(t.raw), t.name);
```

独立实现还应遍历其余向量，比对 `sign_bytes`、签名算法次序、长度、两个标识与费用。遇到差异，先查 23/24、255/256 等 CBOR 长度边界、大小端和精度，再核用途标识与上下文。含随机数的密钥文件、资料包按能否互相打开及核对明文验收。不得把两次加密的字节相等列为要求。

## 逐节检查表

路径省略 `internal/`，明确写出 `cmd/` 的除外。每项列一个或多个可运行的定位用例。口径变化和业务局限还需人工审查。

| 节 | 需要复核的规则 | 代码 | 测试或人工证据 |
|---:|---|---|---|
| 1 | 编码唯一、拒绝非规范输入 | codec | TestGoldenEncoding、TestStrictDecodingRejects |
| 2 | 带用途标识的摘要 | codec | TestSumKnownAnswer、TestSumDomainSeparation |
| 3 | 交易签名与算法隔离 | crypto | TestSignVerify、TestAlgorithmsDoNotCrossVerify |
| 4 | 三公钥和地址、登记 | types、sdkvectors | TestVectors、chain.TestRegisterAndPay |
| 5 | 五类交易、ID、权限、等级 | types、chain | TestAssetID、TestTierBoundary、TestAssetLifecycle、TestAssetRejections |
| 6 | 签名后实际长度、排序 | wallet、chain | TestFeeEstimateIsExact、TestSelectionOrder |
| 7 | 账户和仓单状态转换 | state、chain | TestRegisterAndPay、TestReplayWithAssets |
| 8 | 存在、缺失与历史证明 | smt | TestProofs、TestHistoricalRootsStayReadable |
| 9 | 无效区块、提交凭据 | chain、types | TestInvalidBlocksRejected、TestVerifyCommit |
| 10 | 投票权、分区、安全签名 | types、consensus、privval | TestQuorumThreshold、TestPartitionTwoTwo、TestNoDoubleSign |
| 11 | 广播、重连与追块 | p2p、node | TestNetworkHappyPath、TestNetworkResendAfterReconnect |
| 12 | 创世参数完整、奖励空间 | types | TestLoadGenesisRequiresEveryParam、TestGenesisSupplyLeavesRoomForRewards |
| 13 | 落盘重启及重放 | store、chain、e2e | TestCrashRecoveryAndReplay、TestReplayMatches |
| 14 | 排队、移出、后续重判 | mempool、chain | TestDroppedTxIsReported、TestDroppedBecomesFinalWhenNonceUsed |
| 15 | JSON-RPC 丢弃原因与重提 | rpc、chain | TestDroppedErrorOnTheWire、scripts/sdk_e2e.sh |
| 16 | 资料、授权、附件 | material、cmd/rwa | TestCommitmentBinds、TestSealOpenGrant、TestFilesTamper |
| 17 | 历史重建与锚点 | audit、cmd/rwa | TestVerifyBundle、TestVerifyRejects、TestAuditHonorsFlags |
| 18 | 旧方案与现行规则差异 | types、node | TestAssetID、TestNetworkHappyPath，逐项对读[版本记录](../releases.md) |
| 19 | 假设、未实现能力 | chain、audit | TestAssetRejections、TestVerifyRejects，另审[信任边界](trust-and-privacy.md) |

## 状态与负例

使用同一份创世文件和相同的有序已确认区块。记录每步前后的区块 ID、状态根、发送者余额和 Nonce、仓单版本与持有人、期望错误及实际返回。比较重放时逐高度对齐，不能把两个各自出块的网络直接比较。

| 前置与输入 | 期望结果 |
|---|---|
| 阈值 3,650，分别签发 3,649 天和 3,650 天 | 前者仅算法 1，后者恰为 1 和 2。后续转移与核销继续使用原等级 |
| 双签仓单仅携算法 1，或单签多带算法 2 | 拒绝。不收这笔费用，不消耗 Nonce，不更改仓单 |
| 转让一次后，当前持有人提交期望版本 0 的核销 | 实际版本 1，拒绝。换用正确版本并重新授权才可执行 |
| 同一已签 PAY 在池中及确认后再次提交 | 同一 txid，至多一次扣款及手续费。首次可省略状态，重复时按 pending 或 confirmed 处理 |
| 回复丢失、交易在一个节点移出 | 保留原字节。查该交易及账户，检查 `data.final`。结果不明时仅原样重发，禁止据此新签同一付款 |
| 从创世重放至核销块后重启 | 各高度根、回执、历史证明一致。核销记录保留，不能再次流转 |

## 可复现实验范围

在链仓库根目录运行，先准备 Go 模块指定的工具链。端到端脚本使用临时数据并编译到 `bin/`，请串行运行。SDK 实验另需 Node.js 22+ 和实际受测的压缩包。

```bash
go test ./...
go test -count=1 ./internal/sdkvectors -run '^TestVectors$'
bash scripts/m1_e2e.sh
bash scripts/m2_e2e.sh
bash scripts/sdk_e2e.sh /path/to/eondeed-sdk-0.1.1.tgz
```

2026-12-26 以 公开源码 [9a7ff1b](https://github.com/eondeed/eondeed/tree/9a7ff1b) 的隔离副本执行全量 Go 测试、M1、M2 和 SDK 端到端，均通过。SDK 取自文档站锁定的 0.1.1 安装目录，重新打包后显式传参。脚本省略参数默认下载 0.1.0。该次结果覆盖资料互开、缺签拒绝和丢回复后原样重发等场景，不代表公开节点已部署同一二进制。M3 容器实验另见[开发记录 §6](../03-开发方案.md)。

复核失败时保存首个差异、用例名和版本，不要用 `-update` 消除失败。只有协议变更已评审后才更新向量、同步 SDK 和重跑互操作测试。
