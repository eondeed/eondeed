# A08 原生操作与规则配置草案

**研发草案 · 交易格式 v2。** 现行链的参数和验证者集合在创世时固定，签名等级按存证天数计算，见[协议规格第 5、7、12 节](../02-协议规格-v1.1.md)。本文提出有限的原生规则，尚无现网配置接口。任何配置都不能上传程序、调用外部网址、改变交易解码或直接改写持仓。

## 1. 权限边界

| 来源 | 可决定的事项 | 不可越过的边界 |
|---|---|---|
| 协议及已激活类别 | 支持的操作、最低凭证、强制接收、数量限制、签名策略、必要地区事实 | 新操作、新持有模型须走[版本激活](versioning.md)，不能通过发行方配置开通 |
| 地区授权机构 | [适用地区](jurisdictions.md)的凭证种类、签发方范围、禁止条件和留存要求 | 不可解除协议禁令，也不可覆盖另一适用地区的限制 |
| 发行机构 | 为本人发行的特定类别增设凭证、缩小受让范围、限制委托、要求额外审批 | 无权替其他机构配置，不能授予自身资质、替换持有人或移除强制检查 |
| 节点 | 以指定高度的已确认数据重算规则，验证交易及授权 | 不采信钱包传入的“已合规”标记，不按本机时间或外部服务结果决定有效性 |

例如，仓库可限制某类仓单的受让方必须具有额外保管资质。它不能自行创设“强制收回仓单”的操作。对照 [XRPL 发行选项](https://xrpl.org/docs/concepts/tokens/fungible-tokens/multi-purpose-tokens)和 [Polymesh 凭证条件](https://developers.polymesh.network/compliance/)可看到两类问题分别属于资产能力和参与者资格。以下取值由本草案定义，不表示与外链互通。

## 2. 发行配置

```text
IssuerPolicy = [issuerId, classId, classVersion, revision, validFrom, validUntil,
                extraJurisdictions, extraClaims, allowedAttestors?,
                allowDelegation, requireReview, offerTTL, pickupTTL,
                minRetentionDays]
Claim = [operation, role, credentialKind]
```

配置按 [A06](versioning.md) 的确定性数组编码。revision 从 1 逐个递增。有效区间左闭右开，允许明确写入 uint64 最大值作为远期上限。下表默认值只用于起草工具，签批前必须展开成完整配置，节点不得补缺。缺少该发行机构的生效配置返回 `E_ISSUER_POLICY_MISSING`。

| 字段 | 合法取值及起草默认值 | 合并及绑定 |
|---|---|---|
| extraJurisdictions | 0–16 个地区代码，默认空集 | 在类别必需地区之外取并集，发行时记录的附加地区继续适用 |
| extraClaims | 最多 32 个 Claim，默认空集。操作号、角色和凭证种类必须已注册 | 按对应操作和角色取并集，要求全部满足 |
| allowedAttestors | 缺省为不额外收窄。显式集合含 1–32 个已授权主体 ID | 对适用凭证的可信签发人取交集。无共同签发人时报冲突 |
| allowDelegation | 布尔值，默认 false | 所有适用层都允许才可委托。A09 禁止转委托的操作始终禁止 |
| requireReview | 布尔值，默认 false | 任一层要求就需要独立复核。对签发、转移接收和申请提货生效 |
| offerTTL、pickupTTL | 1–65,535 个区块，默认 100、200 | 取各层最小值。新请求的截止高度不得晚于当前高度加上限，检查加法溢出 |
| minRetentionDays | 1–36,500 天，默认 1 | 取最大下限，超过适用上限则冲突。签发时核对。后续新增保管义务另行留证，不改旧签名等级 |

签发时先核对声明天数是否达到合成下限，未达到报 `E_RETENTION_MIN`。再按已激活的签名策略确定等级。首版沿用 [TierFor](../../internal/types/asset.go) 的策略 1，阈值取协议记录中的 dual_sig_min_days。阈值大于 0 且声明天数大于等于阈值时，等级 2 要求算法 1 和 2，否则等级 1 仅要求算法 1。阈值为 0 表示关闭此项自动双签。举例，阈值 3,650、下限 1 时，3,649 天为等级 1，3,650 天为等级 2。若下限升至 3,650，前者直接拒绝。A09 的身份和批准交易另有固定签名要求。

发行方可选值为空不代表免除上层约束。未知机器码、未注册凭证、集合重复或越界报 `E_RULE_VALUE`。尝试显式关闭已知强制项报 `E_FORBIDDEN`。两个合法来源提出无法同时满足的条件报 `E_RULE_CONFLICT`。同一配置键出现重叠版本不得靠排序选一个生效。

## 3. 合成和绑定

**先区分签发时固定的事实与每次须复查的条件。** 类别版、单位、原始权利依据、签名策略和等级随资产保留。签发时的发行方约束作为存量对象的最低要求。转移时重新认定当前及拟持有人等事实对应的地区，不能让过去某位持有人的个人地区永久附着在后手上。已发生行为的留存义务仍保留。

```text
ref       = [id, revision, contentHash]
scope     = [genesisHash, protocolRef, classRef?, jurisdictionRefs,
             issuerRef?, issueRulesHash?, emergencyRefs]
rulesHash = D("rules", scope)
```

ref 的 id 为登记的对象标识，地区采用地区机器码，版本为该记录的版本号。contentHash 取对应规范记录的 `D("rule-record",record)`，配置正文不含此派生字段或批准本身的 decisionId，决定 ID 作为生效索引的元数据留存。地区内容摘要按 [B02](jurisdictions.md) 的特别定义，含当时有效的例外决定引用。协议规则登记项取 `[D("protocol",[genesisHash]),revision,activationDigest,dual_sig_min_days,registryHash]`。activationDigest 为 A06 激活记录摘要，registryHash 为已批准的代码表、能力及最低凭证要求的归档摘要。protocolRef 取该项首两字段和正文摘要。classRef 取对应 Class 首两字段和正文摘要。issuerRef 的 id 取 `D("issuer-policy",[issuerId,classId,classVersion])`。紧急项使用暂停决定的 decisionId 作 id，revision 固定 1，正文取 B06 的 halt。只选本高度、本范围和操作号匹配的项。各列表按 A06 集合规则排序。操作高度只用于选择记录，不能直接写入摘要，否则同一交易下个高度就失效。A09 的身份、委托、单次批准交易及 B06 的治理交易使用协议引用及适用的紧急措施，其余可选项和地区列表为空。目标业务授权另绑定被批准业务的 rulesHash。

1. 节点按目标操作、主体与对象读出类别和发行主体。取执行高度生效的协议和类别记录，执行 [B02](jurisdictions.md) 的事实采集、地区并集及版本选择。需要某事实而无法证明时不得默认“无适用地区”。
2. 为签发选当期发行配置，scope 中的 issueRulesHash 为空，成功时把 rulesHash 原样写为实例的 issueRulesHash，并保存可展开的 scope。后续操作填入该历史摘要，读取其发行约束和当期配置，逐项取更严格结果。
3. 若命中有效暂停则报 `E_HALTED`。分别核对禁止条件、凭证签发人交集、资格下限和有效期。禁止优先，禁止项不能由新增审批解除。缺地区配置、规则冲突、摘要不符分别报 `E_JURISDICTION_MISSING`、`E_RULE_CONFLICT`、`E_RULES_CHANGED`。其余资格错误按 [A09](identity.md) 返回。
4. 重新执行特定操作的前置检查。已挂起请求的约定期限和内容固定。接收或出库确认时必须重新检查资格和当前规则，原请求不能豁免新增禁令。若仅规则变化，需按新规则重新收集必要批准并签署当前操作。
5. 关闭一项未成交要约、登记风险、追加限制或提交争议不赋予新持有权。此类保护操作按协议、类别和有效紧急措施校验角色，地区和发行配置列表不参与计算，仍带原 issueRulesHash。解除限制、解除争议、取消提货锁定须走完整校验，不得借保护操作转移权利。

## 4. 修改、查询与失败

新建或修改均走[提案和决定](governance.md)。决定引用配置正文摘要、目标键、前序版本、生效高度、批准记录及理由。节点检查主体权限、审批人与被约束对象、批准时限和区间连续性。已排期的下一版使前一版自生效高度起停止用于新操作，原记录及此前的有效选择仍可查询。未经授权的重叠安排拒绝，不能回填过去高度。审批失败、过期或在生效前合法撤回时，现行版本不变。

拟议历史查询输入 `[network, assetId, operation, intendedCounterparty?, height, index]`，network 为链 ID 与创世哈希二元组，index 为块内零基交易序号。返回块 ID、交易前事实、scope、各版本内容摘要、批准决定、签发约束、合成结果及失败原因。无原件时明确缺少哪一项。历史查询不读取最新资料覆盖旧证据。归档见 [A14](audit-history.md)。

## 5. 判定样例

假设合法主体 W，协议要求持有人资格，甲地允许签发人集合 A、B，其他条件均满足。以下各行独立执行，字母为机构别名。

| 输入 | 可判定结果 |
|---|---|
| W 在合规范围内增加复核，允许签发人仅 B，offerTTL=60 | 配置有效。只认 B，接收须独立复核，要约时限至多 60 块 |
| TTL=0 或附加未定义操作 99 | `E_RULE_VALUE`，不登记新版本 |
| W 试图用发行权限提交免除协议持有人资格的变更 | `E_FORBIDDEN`，不能形成生效决定 |
| 另一适用地区只接受 C | 共同签发人集合为空，`E_RULE_CONFLICT`，不得挑选有利地区 |
| 高度 1,200 起更换有效规则，交易在 1,199 预签、1,200 才执行 | 若 scope 改变则 `E_RULES_CHANGED`，余额、版本和持有人不变。查清旧交易后才按新规则重新准备 |
