# A11 电子仓单业务规范草案

**研发草案 · WAREHOUSE_RECEIPT 第 1 版，交易格式 v2。** 本文用 WR-001 对应的 25 吨铜说明从合同到库存的核查。为检验直接签给第三方，设仓库 W 直接签发给存货人甲，甲再转让给乙。这与[现行操作示例](../core/architecture.md)中先签给自己、再转给买方是两条独立路径，不能串成同一笔历史。

## 1. 仓单、货批与主体

入库前先约定仓储合同、所代表的交付请求、是否允许转让、验收标准、原件持有人、仓储费、退货与争议处理。W 核对既有纸质凭据、其他系统登记和在途签发，留存完成作废或排除重复的依据。证据不足则暂停签发。[合规框架](../compliance/framework.md)负责确定所需法律审查，本文只规定可编码的业务动作。

| WR-001 参与者 | 节点按 [A09](identity.md) 复核 | 业务方另行留证 |
|---|---|---|
| 仓库 W，甲地 J-A | 有效绑定、`WAREHOUSE_LICENSE`、登记地、`STORAGE_SITE`。首版要求发行人同时承担保管责任 | 合同、仓库登记、仓位、磅单、盘点表和放货制度 |
| 独立入库核验机构 | 对 W 签发本次入库专用的 `INTAKE_VERIFIED`，签发权覆盖该类别和地区 | 以实测重量、质检、封识和分区记录核对独立批次 |
| 初始持有人甲，甲地 | `HOLDER_ELIGIBLE`、登记地或居住地、对签发意向的 `RECEIVE` 批准 | 同意接收、可打开资料、确认单据与合同一致 |
| 拟受让人乙，乙地 J-B | 同样须具备持有资格及适用地区规定的其他证明，亲自或有效受托接受 | 验证授权副本、附件及货权限制，留接收凭据 |
| 受托人 T | 仅在代办或提货时核对其绑定、适用地区事实和具体授权 | 委托范围、提货人的身份核验与签收单。T 不因此成为持有人 |

第一版限定货物分开存放、按千克整数计量、同一张仓单覆盖一个完整在库批次。W 只登记一个对应场所，`storageSiteId=issuerId`，仓储地按该场所主体的认证事实取得。部门或代理人不能代替场所主体。登记地和仓储地须分别证明，即使两个地区一致。多仓联签、混同库、可替代库存和跨库移单均须另行定义守恒与处置规则。

## 2. 协议字段及去重

签发为 [A10](asset-lifecycle.md) 操作 32，actorId 为 W，expectedVersion 为空。沿用 [A06](versioning.md) 编码及 [A07](asset-model.md) 标识计算。以下 `args` 是操作参数，`extension` 本身是规范编码的字节串。

```text
args       = [classId, classVersion, serial, initialHolderId, rightsRef,
              units, commitment, retentionDays, extension, packageRef]
extension  = C([1, storageSiteId, receiptKey, batchKey, goodsKg,
                intakeRef, intakeCredentialId])
receiptKey = D("receipt-key",[issuerId, receiptRegisterId])
batchKey   = D("batch-key",[storageSiteId, inboundRegisterId])
intakeHash = D("intake",[assetId, issuerId, storageSiteId, receiptKey,
                          batchKey, goodsKg, intakeRef])
```

1. `WR-001` 是仓库登记簿中的展示单号。登记簿对每个单号和入库批次分别分配唯一、稳定、不含个人资料的 32 字节非零内部编号，保留明码对照和修改日志。重复申请必须复用原编号，不随签发尝试换号。资产 ID 由类别、发行主体、网络和发行序号确定，不能拿单号或批次编号充当资产 ID。
2. `intakeRef` 为 A09 证据摘要，kind 取 `INTAKE`，覆盖原始入库记录。核验机构复核登记编号、合同、库位与重量后签发 `INTAKE_VERIFIED`。该种凭证的 evidenceRef 特定为 intakeHash。节点按 intakeCredentialId 读取指定凭证并重算摘要，拒绝借用其他资产或其他重量的入库证明。签发后留存原凭证，后续盘点另行记载。
3. `units=1`，`goodsKg` 为正 uint64，示例为 25,000。扩展版本错误报 `E_CLASS_VERSION`，场所或入库摘要不匹配报 `E_INTAKE_MISMATCH`，数量为零报 `E_QUANTITY`。节点可见整数重量、主体和摘要，原始仓单号、具体地址和货品描述保留在线下。无法接受数量公开的业务不得沿用该版。
4. 成功时在 `R` 写 active 版本 0，写入 A07 的已用序号，并在 `N` 以 receiptKey 写 assetId、在 `B` 以 batchKey 写 `[assetId,goodsKg,true]`。签发前依次查资产及序号、单号、批次。依次报 `E_DUPLICATE_ASSET`、`E_RECEIPT_USED`、`E_BATCH_USED`。对已经出现过的键即使当前占用为 false 也拒绝重用。签发不成功不占用任何新键。
5. 后续流转不转移实际库位。仅 [A12 出库确认](settlement.md)成功将占用标志置为 false，保留重量和映射。批次键防止同一登记记录重复签发，无法识别故意另编入库号或外部重复登记。原始登记簿与独立盘点是必需证据。

## 3. 资料字段分层

现行[模板定义](../../internal/doctemplate/templates.json)及[表单检查](../../internal/doctemplate/doctemplate.go)仅作用于声明该模板的资料。v1 没有项目 schema 也能签发。以下拟要求本类别的业务客户端在签发和接收前均检查 `schema=eondeed/warehouse-receipt/1`。节点只验公开字段与签署的凭证，无法读取加密明文。

| 资料字段 | 钱包检查与示例 | 协议可查项及线下责任人 |
|---|---|---|
| receipt | 必填 number、issue_date、issue_place、contract_date。contract_no、issued_to、issued_by 选填。日期用 YYYY-MM-DD | 节点验 receiptKey 及初始持有人。W 核单号登记和原合同，文字收件人不能替代 holderId |
| operator、depositor | 各自必填 name、address，registration_no 选填 | 节点验主体绑定及权限。登记方核实实名，W 查验存货人是否授权签给指定主体 |
| goods | 必填 name、quantity、unit。示例为铜、`"25.000"`、`"t"`。品规、质量、计量、包装、件数、来源、混同方式等按模板选填。填 value 须同填 currency | 本版只收 kg 或 t，按十进制精确换算为整数千克，拒绝舍入。节点验 goodsKg 与入库证明，盘点人核原始计量记录及分库存放 |
| storage | address 必填，warehouse、location、起止日期、条件与费用选填。结束不得早于开始 | 节点查认证场所地区。W 核实库位和仓储条件 |
| insurance、rights | 保险信息可选，金额须有币种。liens、operator_interest 选填 | 协议不从文本推断留置、优先权或保险效力。持有人与审核人核原件及实际限制 |
| extra、attachments | 补充项按 label、value 成对填写。附件由钱包另加名称、大小及 SHA3-384。上限 20 件、单件 20 MiB、合计 50 MiB | 接收方逐件核实字节、清单与承诺，存档方保护原件和盐。额外文字不能打开新操作 |

模板普通值均为字符串，数量为正十进制文本，整数部分最多 15 位、小数最多 6 位。资料归一化、盐、附件和加密资料包沿用[现行规格第 16 节](../02-协议规格-v1.1.md)。签发端先验模板，再由钱包加入附件清单。接收端先核整份承诺与附件，再分出钱包生成的清单核验业务表单。

```text
commitment = H("rwa/v1/doc",assetId,salt32,canonicalDocumentBytes)
packageRef = D("package",[assetId,recipientId,encryptedPackageBytes])
```

合同摘要 rightsRef 另按 A07 计算。入库、合同和资料各用独立随机盐。packageRef 覆盖交付当时的加密文件原始字节。后续增加授权、重新封装或改变文件排版会产生新副本，须分别留存交付版本。资料承诺不因增加授权而改变。

## 4. 接收、退回与对账

- **W 直接签给甲。** 先交付甲可解封的副本。甲核对资料、数量和权利依据后，为签发意向单独提交 APPROVE，角色 `RECEIVE`。W 提交签发并引用批准。按 [A08](asset-policies.md) 的默认示例，3,650 天触发 W 的同账户双算法签名，仍缺甲的批准就报 `E_APPROVAL_MISSING`。W 自持时可由 W 的签发兼作本人同意，仍须具备持有资格。
- **甲转让给乙。** 甲交付面向乙的加密副本，用该副本的 packageRef 发出 OFFER。乙验证后以相同摘要接受，`deliveryAck` 为 kind 取 `PACKAGE_ACK` 的签收记录证据摘要。节点核对待办、接收主体和 packageRef，不能证明乙实际阅读资料。缺副本、无法解封或内容不符时乙应拒签，任一当事人可按 A10 取消要约。已下载的副本不会自动消失。
- **已接收后要求退回。** 乙向甲重新发起整单转让，双方按当时版本与规则办理。存在争议时先保全和裁定。实物已交付后又退库须重新验货、形成新的入库事实并关联前次出库，不能将旧记录恢复为 active。
- **逐笔及日终对账。** W 按网络、仓库和 batchKey 核对最新可信高度的占用表、实物盘点、入出库流水和待办。每一占用批次应有唯一 active 资产，数量相等。已真实放货但确认待上链的批次单列差异，不能重复放货或再签发。未能解释的差异由 W 停止相关业务，邀请独立核查，并按 A10 登记异常。

| 独立试验 | 应观察到的结果 |
|---|---|
| 更换序号和单号，再用已占用批次，其他资料和凭证有效 | `E_BATCH_USED`，原仓单与库存占用不变 |
| 资料写 25 吨，独立凭证绑定 24,999 千克，扩展写 25,000 | 节点重算与凭证不同，`E_INTAKE_MISMATCH`。若仅明文错误则应由接收方发现并拒签 |
| 要约后乙未取得资料 | 持有人仍为甲。错误副本摘要报 `E_PACKAGE_MISMATCH`。取消后仍归甲 |
| 乙授权 T 提货 | 提货待办的 collectorId 为 T，holderId 仍为乙。T 无该笔授权时拒绝放货 |
