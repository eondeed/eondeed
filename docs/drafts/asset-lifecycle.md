# A10 资产生命周期与异常处置草案

**研发草案 · 交易格式 v2。** 现行 [v1.1 第 5.3 节](../02-协议规格-v1.1.md)只有签发、转移和核销三种仓单操作。转移由持有人签署，核销不需要仓库回执。本文引入新的操作码与中间状态，供研发评审。旧交易继续由[原执行器](../../internal/state/exec.go)解释。

## 1. 操作契约

本版只激活 [A07](asset-model.md) 的整张仓单。前置条件采用 [A08 规则](asset-policies.md)、[A09 身份和批准](identity.md)，编码采用 [A06](versioning.md)。下表中的编号即正文 txType。payload 是下列数组的规范编码字节串。

```text
action     = [actorId, delegationId?, assetId, expectedVersion?, actionId, args]
payload    = C([action, approvalIds])
intentHash = D("intent",[genesisHash,txType,sender,validFrom,validUntil,rulesHash,action])
event      = [assetId,version,txType,actorId,sender,txid,actionId,
              rulesHash,approvalIds,beforeHash?,afterHash]
```

actorId 为行使权利的主体，sender 为实际签名及支付费用的登记地址。actionId 为发起系统为这一次操作生成的非零 48 字节业务标识，同一资产不可复用。ISSUE 的 expectedVersion 缺省，其他操作必须给出旧版本。意向绑定操作、发起地址、声明的作用范围、期限和内容，不含批准交易自身的 ID、费用或 Nonce。批准主体签署该摘要后，执行方把批准 ID 按规范排序填入载荷，最多 16 项。

动作去重键取 `D("action-key",[assetId,actionId])`，以 `X` 空间存储成功动作的 txid，重复动作报 `E_ACTION_USED`。案件以 `D("case-key",[assetId,caseId])` 在 `Q` 空间记录首次开启的 txid，结案后不删除。动作标识或案号格式不符报 `E_ENCODING`。每个成功动作产生一条同名事件，以 `[assetId,version]` 为顺序键。前后记录摘要取 `D("state",Asset)`。签发没有前值。索引另存高度、块 ID、交易下标，不能把索引收到事件的时间作为发生时间。事件可由已签交易和状态重放推导，独立证明须提供 [A14 证据](audit-history.md)。

### 共同费用、签名和失败

全表每个成功动作均由该行操作者的 sender 支付一次正文 fee，最低为[生效基础费加已签字节费](economics.md)，不收 REGISTER 附加费。每份独立 APPROVE 是另一笔计费交易。资产操作使用该实例固定的签名等级，签发按当期策略重算。额外审批不会降低所需等级。

校验依次为 A06 外层、签发或目标存在性、expectedVersion、actionId 去重、A09 主体和委托、终态、A08 规则及资格、签名、下表业务条件、操作所需的独立批准。已核销对象收到不允许的业务操作时直接报 `E_REDEEMED`，不再查找已清除的待办及其审批。其余业务条件按限制与争议、待办、期限、单据的顺序判定。拒绝不写事件、不改余额、Nonce、库存占用、批准消费记录或版本。成功时在同一原子提交中写入这些变化，发送者 Nonce 加一。签发产生版本 0，其余每次成功包括挂起、撤回、限制和登记异常均加一，溢出报 `E_VERSION_OVERFLOW`。

## 2. 允许的状态与转换

`status` 只有 active、redeemed。待办、限制和争议分别编码，不能彼此覆盖。

- `pending` 最多一项，取 `[kind,requestId,openedAt,deadline,args]`，kind 取创建操作号 33 或 41，requestId 为创建动作的 txid，openedAt 为确认高度。args 保存原操作的完整参数，外层 deadline 须与其中的值完全一致。到期不自动写树，清理须提交明确操作。
- `restrictions` 至多 16 项，每项 `[restrictionId,authorityId,reasonCode,orderRef]`，标识取追加交易的 txid。限制按 ID 排序。首次出现有效限制即阻止新转移、接受和提货，撤去一项不解除其余限制。
- `dispute` 最多一项，取 `[caseId,openedBy,evidenceRef]`。未结案期间同样阻止处分。限制和争议均不改变持有人。待办已存在时保留，涉及证据冲突应先解决争议再完成交付。

表内“空闲”要求 active、无待办、无限制、无争议。“可处分”要求 active、无限制、无争议，另查表中指定待办。对已核销对象仅允许追加事后异常、争议及结案记录。直接授权或有效受托均可按 A09 代表业务主体，执行限制、裁定和仓库正式回执须由对应机构直接签署。

| 操作、授权者 | args 及前置条件 | 成功后状态及同名事件 | 典型拒绝 |
|---|---|---|---|
| 32 ISSUE，合资格发行人 W | 见 [A11](warehouse-receipt.md)。目标、单号和批次未占用，初始持有人已同意 | 新建 active，锁定批次，写初始持有人 | `E_DUPLICATE_ASSET`、`E_BATCH_USED` |
| 33 OFFER，当前持有人 | `[toId,packageRef,deadline]`，空闲，接收人合格且不同，期限在 offerTTL 内 | 新建转让待办，持有人暂不变 | `E_SELF_TRANSFER`、`E_PENDING` |
| 34 ACCEPT，指定接收人 | `[requestId,packageRef,deliveryAck]`，可处分、对应要约未到期，资料摘要一致、签收依据非空 | 接收人成为持有人，清除待办 | `E_OFFER_EXPIRED`、`E_PACKAGE_MISMATCH` |
| 35 CANCEL_OFFER，原持有人或接收人 | `[requestId,reasonCode]`，仍有该要约。接收方拒绝、双方之一取消或持有人清理到期请求均可 | 清除待办，原持有人不变，限制保留 | `E_PENDING_MISMATCH` |
| 36 RESTRICT，已登记的限制执行机构 | `[reasonCode,orderRef]`，active，存在覆盖资产与该操作的有效命令 | 追加独立限制，保留待办 | `E_ORDER_INVALID`、`E_LIMIT` |
| 37 LIFT，原执行机构或明确的继任者 | `[restrictionId,releaseOrderRef]`，核对原令和解除依据 | 仅去掉指定限制 | `E_RESTRICTION_UNKNOWN` |
| 38 OPEN_DISPUTE，持有人、待接收人或仓库 | `[caseId,evidenceRef]`，无在办争议，案号未用 | 建立争议并阻止处分 | `E_DISPUTE_OPEN` |
| 39 RESOLVE_DISPUTE，按范围获准的独立裁定机构 | `[caseId,rulingRef]`，指定案件存在且有有效结案依据 | 关闭争议，既有锁定与持仓保持，裁定留痕 | `E_CASE_UNKNOWN`、`E_ORDER_INVALID` |
| 40 CORRECT，发行人 | `[annotationRef]`，空闲，持有人另行批准，仅追加非权利性勘误说明 | 事件关联说明，原承诺及字段保留 | `E_APPROVAL_MISSING`、`E_ENCODING` |
| 41 REQUEST_PICKUP，当前持有人 | `[pickupId,collectorId,goodsKg,deadline,mandateRef?]`，空闲、整批、提货人授权有效 | 新建提货待办，持有人不变 | `E_PARTIAL_UNSUPPORTED`、`E_FORBIDDEN` |
| 42 CONFIRM_RELEASE，原仓库 | `[requestId,pickupId,receiptId,receiptRef]`，可处分、匹配待办且已实际整批出库，按 A12 核回执 | 置 redeemed，清除待办和库存占用，保留批次历史 | `E_RECEIPT_CONFLICT`、`E_PENDING_MISMATCH` |
| 43 CANCEL_PICKUP，持有人 | `[requestId,pickupId,noReleaseRef]`，可处分，仓库已批准未出库事实 | 清除提货待办，保留占用和持有人 | `E_RELEASE_UNKNOWN` |
| 44 RECORD_INCIDENT，持有人或仓库 | `[caseId,evidenceRef]`，存在不一致证据。未结案时只能引用在办案号 | 首次建立争议，后续追加证据。终态也不复活 | `E_DISPUTE_OPEN` |

45–47 预留，收到即拒绝。reasonCode 是经协议登记的 ASCII 代码，caseId 是新案非零 48 字节标识。命令、解令、裁定、勘误和异常材料的摘要依 A09 取证据类型 `RESTRICT_ORDER`、`LIFT_ORDER`、`RULING`、`ANNOTATION`、`INCIDENT`。限制机构和裁定人须有类别、地区与资产范围均匹配的具名授权。命令以独立授权机关对操作意向的 APPROVE 为依据，角色分别为 `RESTRICT_ORDER`、`LIFT_ORDER`、`RULING`，链下原文与表中的摘要配套。无对应机构或授权时操作关闭。禁止发行人仅凭发行身份执行强制划转、销毁或没收。

## 3. 业务约束与可判定用例

发起和接受均检查资格。过期定义为执行高度不小于 deadline。要约与提货请求的 deadline 须严格晚于发起高度且不超过适用上限，越界报 `E_DEADLINE`。审批必须正好覆盖所需角色，缺少批准报 `E_APPROVAL_MISSING`，冒用他人身份或未获地区要求的权限报 `E_FORBIDDEN`。需要额外复核时增加独立 `REVIEW` 批准。CORRECT 由持有人以 `HOLDER` 角色批准。发行人自持时可直接签署。争议、限制、确认提货时效详见 [A12](settlement.md)。

| 起点与按序提交的请求 | 唯一预期 |
|---|---|
| WR-001 归甲，版本 0。两笔不同 actionId 的转让要约均指向版本 0，账户 Nonce 连续 | 第一笔成功后仍归甲，版本 1。第二笔报 `E_STALE_VERSION`。若两个 Nonce 相同，先按账户序号拒绝 |
| 乙接受第一份要约，引用版本 1 | 转给乙，版本 2。其后原要约不能再消费 |
| 版本 2 加入有效限制，乙按版本 3 提交转让 | 限制成功，转让报 `E_RESTRICTED`，版本保持 3。只有争议时相同输入报 `E_DISPUTED` |
| 无限制的版本 2 申请整批提货并确认 | 申请后版本 3，确认后版本 4、已核销。原样重交同一交易只返回历史结果。新动作指向版本 4 再核销报 `E_REDEEMED` |
| 同一仓单申请质押、部分提货或强制划转 | 质押及强转无操作码，报 `E_OPERATION`。部分提货报 `E_PARTIAL_UNSUPPORTED`。限制记录不能代替质权设立或处分依据 |

现有 [TestAssetLifecycle、TestAssetRejections](../../internal/chain/asset_test.go)验证 v1 整单流转。上表是新增一致性样例，尚无对应实现或通过记录。
