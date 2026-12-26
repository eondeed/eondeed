# A12 支付、提货与失败处理草案

**现行边界。** [v1.1 第 5 节](../02-协议规格-v1.1.md)中 PAY 和 TRANSFER 各有自己的正文、手续费、Nonce 和确认结果。若乙已向甲付款，甲随后用旧仓单版本转让失败，乙的付款仍然生效。REDEEM 也只要求符合条件的持有人提交，不询问仓库。可在[状态执行逻辑](../../internal/state/exec.go)分别查到三条路径。核销交易不能证明货物已出库。

下文为拟议 v2 仓单操作和机构间对账约定。付款沿用现行通道，仓单仍独立转让。该草案不提供跨系统原子交割、自动退款、资金托管或部分提货。

## 1. 一笔业务，三本记录

甲出售 WR-001，乙付款、接收，再申请提取 25 吨铜。收款方、付款方和 W 先约定交付顺序、完成期限、失败处理责任、可接受的支付凭据与退款条件。业务系统分别追踪资金、仓单和实物，不能以其中一个成功代替其他两项。下列关联表保存在授权方的业务系统中，不增加 PAY 字段。

```text
Order = [businessId,chainId,genesisHash,assetId,sellerId,buyerId,
         amountMinor,currency,termsRef]
Leg   = [businessId,leg,attempt,actionId?,txid?,wid?,position?,
         externalRef?,evidenceRef?,result]
position = [height,blockId,index]
```

按 [A06](versioning.md) 编码。businessId 是由订单方分配的非零 48 字节标识。amountMinor 是正 uint64，currency 是约定机器码，币种精度在签署的合同中固定。termsRef 和外部单据按 [A09](identity.md) 证据摘要留存，原文、盐和支付流水号留在线下。externalRef 由经办系统对支付或仓储机构内部唯一流水登记的稳定标识计算，`D("external",[institutionId,ledgerEntryId])`。同一流水不得绑定两个订单或两个退款动作。

- leg 区分 `PAYMENT`、`OFFER`、`ACCEPT`、`PICKUP`、`RELEASE`、`CANCEL`、`REFUND` 和 `INCIDENT`。每个 leg 的 attempt 从 1 递增。每次重新签名产生的新尝试另起一行并关联此前结果。完全相同的重发复用原行。
- result 区分 `PREPARED`、`UNKNOWN`、`CONFIRMED`、`REJECTED`、`CONFLICT`。按业务编号、阶段和尝试号追加状态日志。只有取得已确认交易及其位置或约定的外部终局凭据才能写 CONFIRMED。拒绝的链上尝试无确认位置。链下流水缺失与查无记录均须保留检索依据。
- 链上付款核付款地址、收款地址、金额与确认位置，外部付款核独立的清算流水。出款不能从仓单 OFFER 的确认推断。收到退款应作为新 leg 留存，原付款行仍保持成功。
- 节点超时、钱包中断或仓库接口暂不可用时先标 UNKNOWN，查询原交易、账户和外部台账，在查清前禁止再支付、再出库或换号重试。浏览器尚未索引不构成失败。对账方应区分节点暂不保留和交易永远不能再入块两种情况，见[现行规格第 14、16 节](../02-协议规格-v1.1.md)。

[Stellar SEP-6 指南](https://developers.stellar.org/docs/platforms/anchor-platform/sep-guide/sep6)展示钱包、服务机构与链外存取款事件的协作。[Polymesh 结算](https://developers.polymesh.network/settlement/)将参与方确认、锁定及执行分开。这里借鉴分阶段核对的方法。以下锁定只作用于仓单的处分，资金通道仍须单独对账。

## 2. 从申请到确认

转让依 [A10](asset-lifecycle.md) 和 [A11](warehouse-receipt.md) 办理。发出 OFFER 仅挂起转让，乙成功 ACCEPT 后才成为持有人。举例，签发给甲为版本 0，甲发出要约为 1，乙接受为 2。此后按下表办理。每项按 A10 签名、计费及核对旧版本，成功各加一。

| 步骤 | 发起者与载荷 | 必须满足的条件与结果 |
|---|---|---|
| 41 REQUEST_PICKUP | 乙本人或代表乙的 T。`[pickupId,collectorId,goodsKg,deadline,mandateRef?]` | 持有人是乙，空闲，申请量等于扩展重量。截止高度在 `(h,h+pickupTTL]` 内。锁定待办，requestId 取该交易 ID，版本 3 |
| 线下放货 | W 检查可信链头、待办、提货人、授权、限制和仓位 | 只能在截止高度前对该请求放货一次。核实整批出库和签收后生成回执。此步骤本身不改链 |
| 42 CONFIRM_RELEASE | W 直接提交 `[requestId,pickupId,receiptId,receiptRef]` | 待办匹配、可处分、回执未用、提货人已批准签收。成功后版本 4，redeemed，清除待办和库存占用，保留记录 |
| 43 CANCEL_PICKUP | 乙提交 `[requestId,pickupId,noReleaseRef]` | 仅当可处分且 W 直接批准未出库事实。成功后版本 4，仍为 active，批次仍在库，可另起申请 |
| 44 RECORD_INCIDENT | 乙或 W 提交 `[caseId,evidenceRef]` | 对账出现矛盾、无法核清或有争议时登记。保留现有待办、持有人和核销状态，未结案时不得转让或放货 |

**申请人和提货人分开核验。** pickupId 为仓储系统分配的非零 48 字节标识，按 W 唯一，已取消也不得复用。实际执行申请的地址若属于代理人须在 action 中引用 A09 的有效委托。提货人为乙时 mandateRef 缺省。T 代为领货时，该字段须引用乙授权 T 领本批货的证据摘要，节点核对乙到 T 的有效委托，定到本仓单、操作 41 及相同 mandateRef。委托代领须满足 A08 的 allowDelegation。若有多份有效委托，选择 delegationId 按字节序最小的一份并留证。T 仅获代提交权限的委托不得用于领货，授权书记载的实际范围由 W 核查。乙本人发起、T 领货时同样须查这份委托。涉及 T 时还需 [B02](jurisdictions.md) 规定的事实与资格。W 在实际放货前重查，委托撤销或已过期即停止。放货前还须核提货人能独立签收。若提货人与 W 相同，第一版不得受理申请，报 `E_FORBIDDEN`。提货地址和车牌等保存在线下。

## 3. 出库凭据、锁定与重复提交

W 在仓储系统中以 `[assetId,requestId,pickupId]` 建立唯一出库指令。先锁仓位，在放货口复核请求未变、数量和放行权限，再将出库结果写回同一指令。取消处理也须取得这把业务锁。不得在出库未决时签发未出库证明。链上状态与线下闸口之间无法原子提交，发现并发异常须停止后续操作并保留两个时点的记录。

```text
release = [genesisHash,assetId,batchKey,requestId,pickupId,receiptId,
           collectorId,goodsKg,dispatchRecordRef,signedDeliveryRef]
receiptRef   = D("release",release)
noReleaseRef = D("no-release",[genesisHash,assetId,requestId,pickupId,
                               inventoryCheckRef])
```

receiptId 为 W 给原始出库流水分配的非零 48 字节稳定标识。dispatchRecordRef、signedDeliveryRef、inventoryCheckRef 依次对应出库记录、提货人签收单与未放货盘点表，按 A09 的 `DISPATCH`、`DELIVERY`、`IN_STOCK` 留存。节点不读取单据明文，由当事人重算摘要后分别签署。

- 出库确认前，实际提货人对本次 42 意向直接提交角色 `RELEASE_ACK` 的 APPROVE。W 提交确认时引用该批准。双方签名覆盖同一回执摘要。仓库不能以自己的双算法签名替代另一方签收。若提货人与 W 为同一主体，首版不允许自行确认，须先走经评审的独立交付方案。
- 取消时 W 对本次 43 意向签署 `NO_RELEASE` 批准，绑定 noReleaseRef。既未取得实际签收也未取得未放货依据时，不能选取有利分支。未能确认未放货时不得申请取消。noReleaseRef 为全零值时节点报 `E_RELEASE_UNKNOWN`，非零但缺少必需批准时按 A10 返回 `E_APPROVAL_MISSING`。
- 协议拟以 `D("pickup-key",[issuerId,pickupId])` 和 `D("release-key",[issuerId,receiptId])` 分别在 `P`、`L` 名称空间记录申请与回执。值依次为 `[assetId,requestId]`、`[assetId,requestId,receiptRef,txid]`。已用申请号报 `E_PICKUP_USED`，已用回执号用于另一笔有效待办报 `E_RECEIPT_CONFLICT`。同一笔已确认交易重发仅查询原结果。接口收到相同回执号、相同请求且相同摘要时返回原记录，不能二次扣库存。

## 4. 超时与补救

以高度 1,210 发起、1,250 到期为例。1,249 尚可放货，1,250 起不得启动新的实物交付。超时本身不写交易、不解锁。W 与乙须查出库流水和盘点。确认未放货则可走 43。若截止前已经发货而链上确认延迟，保留原始放货时刻及观察高度，重新检查当前资格和规则，取得提货人、持有人及独立复核人的新批准后方可补记 42。此时额外角色为 `HOLDER` 和 `REVIEW`，持有人亲自提货时 `RELEASE_ACK` 同时满足本人确认，复核人须独立。规则阻止确认、证明不足或出现多份冲突回执时转入 44，裁定结案本身不代替 42 或 43。

| 独立场景 | 观察与处理 | 不允许的处理 |
|---|---|---|
| 乙已付款，甲的转让失败 | 核付款成功及失败原因，甲乙重新核持有人、旧版本和意愿。按合同重新转让或由收款方另行退款，记录新交易或外部流水 | 当作付款失败重复扣款，宣称自动退款 |
| 链已核销，仓库未出库 | v1 可发生。v2 若回执失实亦可能发生。W 暂停批次、盘点并核签收。v2 可登记终态异常，v1 在业务台账开案，由双方依裁定补交或赔付 | 修改已确认历史，自动复活仓单或凭核销单再放货 |
| 重复回执 | 相同指令和摘要回读原结果。相同编号不同摘要隔离两份证据并开案。新交易对已核销版本再确认报 `E_REDEEMED` | 重复扣减 25 吨库存或将冲突内容覆盖原件 |
| 乙想先提 5 吨 | 5,000 与扩展 25,000 不同，报 `E_PARTIAL_UNSUPPORTED`，版本保持 2，无待办。实物若误发 5 吨须盘点剩余 20 吨并登记差异 | 将原单自行改成 20 吨、自动拆单或整单核销 |

对账收尾必须分别列明付款状态、当前持有人和版本、待办、实际出库量、回执与未结差异。每笔异常附责任方、处置时间、后续单据及[审计目录](audit-history.md)引用。任何缺口保留为未结事项。
