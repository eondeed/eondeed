# A07 通用 RWA 资产模型草案

**研发草案 · 交易格式 v2。** 现行链只处理不可分电子仓单。本草案定义原生类别与实例的共同结构，首个可申请激活的类别为仓单。本文中的“持有”指协议记录的控制关系，线下请求权、优先顺位和交付依据另由合同及适用规则界定。

## 1. 类别、实例与权利

类别约定可执行的操作和计量方式。实例引用确切的类别版本，发行方不能靠更改显示名称、增加 JSON 字段或上传程序来添加一种操作。相同货物可以有多个描述文件，资产 ID 只标识一次签发，实物查重另见 [A11](warehouse-receipt.md)。

沿用 [A06 的编码](versioning.md)。下列数组是规范顺序。所有带 `Id` 或 `Hash` 的二进制字段为 48 字节，地区机器码、模板名等按各自定义处理。

```text
Class = [classId, classVersion, code, rightsCode, holdingMode,
         unit, scale, maxUnits, operations, templateId, extensionVersion]
Asset = [classId, classVersion, issuerId, holderId, rightsRef,
         units, commitment, retentionDays, policyVersion, tier,
         issueRulesHash, status, version, pending?, restrictions,
         dispute?, extension]
```

| 结构 | 约束和写入者 |
|---|---|
| 类别身份 | `classId = D("class",[genesisHash,code])`。code 为已注册的 ASCII 机器码。初版版本 1，后续每次加一，旧版本保留。只有按[治理流程](governance.md)批准的内置类别可激活 |
| 类别约束 | `rightsCode` 为权利描述代码，`holdingMode` 为持有模式代码。单位为区分大小写的机器码，`scale` 为 0–18 的整数，`maxUnits` 为正整数。操作号集合不得超出节点已实现的该类操作 |
| 发起主体 | `issuerId`、`holderId` 引用 [A09 主体](identity.md)。发交易的地址可能属于受托人，不能直接写成权利人。发行人一经确定不可改 |
| 权利依据 | `rightsRef = D("rights",[assetId,salt,contractBytes])`，盐为独立随机 32 字节，合同原始字节和盐由业务方保存。合同变更须另有经批准的更改流程，首版不支持替换 |
| 数量 | `units` 为正 uint64，签发时不得超过类别上限。首版整项转让，只能改变 holderId。核销保留历史数量，活跃总数只求和 active 对象 |
| 资料与签名 | `commitment` 为资料承诺。`retentionDays` 为 1–36,500 的整数。节点从有效策略生成 `policyVersion`、`tier` 和 `issueRulesHash`，三者均不可由后续动作改写 |
| 状态 | `status` 用 1 表示 active，2 表示 redeemed。版本从 0 开始。待处理请求、限制集合和争议按 [A10](asset-lifecycle.md) 更新，终态不得再次流转 |
| 扩展 | `extension` 是按所属类别的 extensionVersion 编码的字节串，须逐字段验证。未知结构拒绝。模板只规定资料内容，不能替代扩展解码 |

## 2. 唯一身份与状态存储

```text
assetId = D("asset",[genesisHash,classId,issuerId,serial])
classKey = D("class-key",[classId,classVersion])
serialKey = D("serial",[classId,issuerId,serial])
```

`serial` 是发行系统生成并持久化的 32 字节随机发行序号，非零。发行人先算 assetId，再生成与之绑定的合同摘要、资料承诺和接收意向。此顺序允许在首次提交之前交付资料，并避免费用重估或受托人账户序号变化改变资产身份。序号不包含客户资料或仓单明码。serialKey 不含 classVersion，相同类别升级也不能复用旧序号。

在现行稀疏默克尔树的路径规则下，拟新增单字节名称空间 `C` 保存类别、`R` 保存实例、`U` 保存已用序号到 assetId 的映射。键分别为 classKey、assetId、serialKey，值按规范编码。与旧仓单小写 `r` 隔离。引用目标须带格式。跨格式查找不得自动回退。发生键冲突时整笔拒绝，报告 `E_DUPLICATE_ASSET`。

签发前按同一状态视图检查序号、实例和类别专属唯一键，全部通过才一次写入。已用序号、已核销对象与已作废业务标识不删除。RPC、索引和导出文件至少携带网络身份、格式、类别版本、资产 ID、观察高度与块 ID。按高度查询时，取当时的持有人、数量和版本，不能拼接最新历史。

## 3. 对照当前仓单的全部字段

现行 [Asset](../../internal/types/asset.go) 和[协议规格第 5.3 节](../02-协议规格-v1.1.md)的原始字节保持不动。下表供读取端对照，不构成自动迁移。

| v1 字段 | v2 概念 | 不得推断的内容 |
|---|---|---|
| Issuer | issuerId | v1 地址没有机构认证含义 |
| Holder | holderId | 旧地址不能直接改写成新主体或受托关系 |
| Commitment | commitment | 缺失盐和原件时不能反推出合同或数量 |
| RetentionDays | retentionDays | 声明天数不证明文件已保存 |
| PolicyVersion | policyVersion | 当前为 1，独立于模板和类别版本 |
| Tier | tier | 1、2 分别为单算法和双算法，均由同一账户签名 |
| Status | status | v1 有效或已核销均不能补推出库回执 |
| Version | version | v1 每次转移或核销加一，v2 还计入中间操作 |

旧资产 ID 仍按链 ID、发行地址和签发 Nonce 计算。读取端可显示“整张仓单一份”，但不能为旧记录伪造 serial、规则摘要、资质或凭证。

## 4. 仓单实例与份额检验

WR-001 的类别为 `WAREHOUSE_RECEIPT`，版本 1，`rightsCode=DELIVERY_CLAIM`，`holdingMode=SINGLE`，`unit=receipt`，`scale=0`，`maxUnits=1`。模板为 `eondeed/warehouse-receipt/1`，扩展版本 1。操作集合见 A10。仓库 W 直接签给甲后，实例为 1 张，货物量另由仓单扩展固定为 25,000 千克。将货物写作 25 吨不会生成 25 份持仓。

**仅作表达能力检查。** 假设另一类资产需要 100.00 份权益、精度 2。最小单位总量为 10,000，甲持有 6,250、乙持有 3,750。转 0.01 份后应为 6,249 和 3,751。输入 0.001 份须拒绝，禁止四舍五入。持有量和锁定量分别按主体记录，锁定量不能再计入总量。任一主体不得负数，余额求和须检查溢出，且等于已发行减已注销的数量。

本版没有多主体余额表、份额转让和部分注销操作。对上述类别的激活请求返回 `E_HOLDING_MODE`，禁止把两个主体放进一个 holderId 或把余额写进模板后宣称已完成转让。要进入后续版本，须补齐余额键与状态证明、发行上限、冻结和赎回单位、事件及审计重建向量，再通过能力激活。

## 5. 一致性检查

- 对同一网络、类别、发行主体和序号重新构造请求，即便换了经办地址，assetId 仍相同。首笔成功后第二笔必须失败，原持有人和版本不变。
- WR-001 输入 `units=0`、`units=2` 或错误单位，返回 `E_QUANTITY`。增加附件不改变持有模式。已有同批次但新序号时由 A11 拒绝重复占用。
- 读取未知类别版本报 `E_CLASS_VERSION`，不按最新模板重解。旧签发版本 0 和新系统的类别版本 1 能在同一导出中独立呈现。
