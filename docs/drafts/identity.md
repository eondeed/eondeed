# A09 身份、机构资质与授权草案

**研发草案 · 交易格式 v2。** 当前 [REGISTER](../02-协议规格-v1.1.md) 只把三把公钥登记到地址。现行[节点签发检查](../../internal/state/exec.go)没有仓库资质名录。钱包通讯录里的“已核验”是本地信息。以下身份、凭证、委托和批准记录均为新增设计。

## 1. 一笔签发要回答的五个问题

| 问题 | 核验方和依据 | 证明范围 |
|---|---|---|
| 谁控制发起地址 | 节点检查登记公钥与交易签名 | 对应账户授权了本次操作 |
| 该地址代表哪个主体 | 身份登记机构确认绑定，节点读取有效绑定 | 地址与特定主体在该时点存在登记关系 |
| 该主体是否可作为仓库发行 | 资质机构签发有范围的凭证，节点按 [A08](asset-policies.md) 取可信签发人集合 | 仅证明该机构作出资质声明 |
| 谁被允许代表机构操作 | 主体控制账户设置有期限的委托，节点核对动作与对象 | 受托人不能凭经办权限取得持有权 |
| 货物是否确实入库 | 仓库、盘点人和必要的独立核查人保管原始凭据 | 需另验 [A11 的入库和批次记录](warehouse-receipt.md) |

[ERC-3643](https://eips.ethereum.org/EIPS/eip-3643)将合约身份登记、声明签发方与转让合规分开。[Stellar 的资产访问说明](https://developers.stellar.org/docs/tokens/control-asset-access)区分发行、分发和持有人。这里将各项权力分配给原生角色，外链登记或合约身份不自动获得本链权限。

## 2. 记录与编码

按 [A06](versioning.md) 的数组、可选项和高度规则编码。身份服务不参与节点执行时的网络请求。拟在同一状态树下增加 `I` 主体、`K` 凭证、`D` 委托、`A` 批准四个名称空间。键为相应 ID，值为创建内容与后续事件指针。历史查询须指定高度和交易下标。

```text
Subject     = [subjectId, controller, registrarId, bindingRef, validFrom, validUntil]
Credential  = [credentialId, subjectId, attestorId, kind, classId?,
               jurisdictionId?, factCode?, evidenceRef, validFrom, validUntil]
Delegation  = [delegationId, principalId, agentId, agentAddress, classId,
               assetId?, operations, validFrom, validUntil, mandateRef]
Approval    = [approvalId, subjectId, delegationId?, role, intentHash,
               validFrom, validUntil]
```

- 主体 ID 取 `D("subject",[genesisHash,registrarId,random32])`，随机数不得重复或由证件号直接推导。controller 是唯一已登记控制地址。登记机构 ID 由 BIND 的发送地址和当前有效的登记机构名录唯一确定。首批登记机构及其控制地址由已批准的启动配置列明，禁止任意登记账户给自己授予登记机构角色。
- 其余三类 ID 均为创建交易的 txid，载荷省略派生 ID。普通绑定、审查材料和委托书使用 `D("evidence",[genesisHash,kind,salt32,fileBytes])`，每份取独立 32 字节随机盐。绑定和委托记录分别用 `BINDING`、`MANDATE` 作 kind，普通凭证与其种类同名。特例是 [A11](warehouse-receipt.md) 的 `INTAKE_VERIFIED`，凭证直接绑定本次入库摘要。凭证种类使用注册代码，例如 `WAREHOUSE_LICENSE`、`HOLDER_ELIGIBLE`、`RESIDENCE`。地区事实按 [B02](jurisdictions.md) 展开。种类与 factCode 分别为 `REGISTRATION/REGISTERED`、`RESIDENCE/RESIDENT`、`STORAGE_SITE/STORAGE`。jurisdictionId 指向唯一地区代码，或由协议登记、以 `SET-` 开头的完整集合代码。集合映射绑定协议版本，不得原位修改。
- 期间必须非空。记录自创建交易成功后且到达 validFrom 才有效，在 validUntil 所在块即无效。交易有效期与载荷所指凭证期限各自校验。撤销事件保存 `[id,height,index,reasonCode,evidenceRef]`，从该交易之后立即失效。被撤销记录不得复活或原地延长。

## 3. 管理交易与权限

下表每个载荷单独编码为字节串。每项由 sender 依 A06 发出，使用已登记账户的双算法签名，与其他交易共用该账户的 Nonce 序列和费用通道。失败不产生记录和扣款。成功写入记录、消耗一个发送者 Nonce 并生成以操作名为代码的事件，事件带 txid、目标 ID、块高、下标。

| 操作号和名称 | 载荷 | 签署与检查 |
|---|---|---|
| 48 BIND | `[random32,controller,bindingRef,validFrom,validUntil]` | 获授权的登记机构直接签发。核对地址已登记，链下留存控制方确认，拒绝重复 ID 和一址多主体有效绑定 |
| 49 END_BINDING | `[subjectId,reasonCode,evidenceRef]` | 原登记机构或获批准的继任机构终止绑定。暂停相关操作，历史身份关系保留 |
| 50 ATTEST | Credential 去除 credentialId | 由已获该种类、类别和地区授权的 attestorId 控制地址签。资质签发人不得为资格受审人，禁止反向追认已发生交易 |
| 51 REVOKE_CREDENTIAL | `[credentialId,reasonCode,evidenceRef]` | 原签发机构或明确获准的撤销机构签。失去签发资格后只能由仍获授权者处理 |
| 52 DELEGATE | Delegation 去除 delegationId | principalId 直接签。代理地址须对应 agentId，操作非空、在允许集合内，期限不得长于双方绑定。仓单签发可按类别授权，其余业务动作须定到实例 |
| 53 REVOKE_DELEGATION | `[delegationId,reasonCode,evidenceRef]` | 委托方直接撤销或代理人直接放弃，未完成业务仍需另行处理 |
| 54 APPROVE | `[subjectId,delegationId?,role,intentHash]` | 由批准主体签。批准期限取本笔正文的有效期。只有允许委托的业务角色可附 delegationId |
| 55 WITHDRAW_APPROVAL | `[approvalId,reasonCode]` | 批准主体直接撤回尚未消费的批准，已消费则报 `E_APPROVAL_USED` |

批准接收、签收、未出库确认、复核、命令和裁定均须由批准主体直接签。首版仅允许 `HOLDER` 角色在类别、地区和发行配置均允许时受托批准，委托须覆盖被批准的具体动作和资产。节点在 APPROVE 时检查批准人和委托的基础有效性，消费时才可从完整意向复核其业务范围。更新资质须创建新凭证，并对失效的原件另作撤销。唯一地区事实出现相互矛盾的有效凭证时报冲突，不按较新日期覆盖。撤销后原交易不会作废。绑定失效会阻止依赖该绑定的授权，不能把持仓自动移给新地址。控制地址遗失或更换须按[托管与恢复草案](custody.md)处理，首版没有管理员替签入口。

## 4. 执行时判断

1. 检查控制地址、主体和登记机构授权。无绑定或绑定失效分别报 `E_SUBJECT_MISSING`、`E_BINDING_INACTIVE`。经办人与委托方相同时不能借自身委托另计一次审批票。
2. 操作者不是本人控制地址时，必须明确引用一份委托。依次核对委托方、代理主体和地址、类别和实例、操作号、撤销位置和高度窗口。范围错误报 `E_FORBIDDEN`，已撤销报 `E_DELEGATION_REVOKED`，窗口外报 `E_DELEGATION_INACTIVE`。禁止转委托。登记、签发资质、再授权和治理表决仅允许主体直接操作。
3. 节点按状态索引和规则枚举所需凭证，不能由发送者自行删减。对每项要求，先筛主体、种类、范围和可信签发机构，再看生效、撤销与到期。任一完全有效者可满足普通要求，有多个时取凭证 ID 字节序最小者写入判定依据。禁止性凭证只要一份仍有效就阻断。唯一事实冲突优先按 B02 拒绝。
4. 无匹配凭证报 `E_CREDENTIAL_MISSING`。有匹配但全部无效时按已撤销、已到期、尚未生效的顺序返回 `E_CREDENTIAL_REVOKED`、`E_CREDENTIAL_EXPIRED`、`E_CREDENTIAL_NOT_YET_VALID`。多个必需项同时缺失时按 Claim 规范排序报告第一项。地区事实和地区强制资格也使用上述分类，参见 [B02](jurisdictions.md)。
5. 校验 [A10 业务意向](asset-lifecycle.md)或 [B06 治理意向](governance.md)。检查每份批准的角色、摘要、有效期、未撤回和未消费状态，并重新核对当前权限。独立角色按 subjectId 去重，额外复核人须独立于发起人与受让人。仅在目标操作成功时原子标记消费。治理审批在决定高度核对，后续激活按决定有效性处理，无须审批人持续任职。已消费、已撤回、窗口外和不匹配的批准依次报 `E_APPROVAL_USED`、`E_APPROVAL_WITHDRAWN`、`E_APPROVAL_EXPIRED`、`E_APPROVAL_MISMATCH`。

## 5. 最小披露和测试

链上保留假名化主体标识、必要事实代码、作用域、证明摘要、期限和撤销记录。姓名、证件号码、证照扫描件、电话、精确地址和委托书原文由经授权的业务方保存。地址、地区和活动仍可关联，导出时应区分审核所需与可公开信息。

| 同一笔 W 签发请求，其他条件通过 | 预期结果 |
|---|---|
| 只有 REGISTER，无主体 | `E_SUBJECT_MISSING`。已绑定但无仓库资质则为 `E_CREDENTIAL_MISSING` |
| 资质区间 [800,900)，在 899 由 W 直接签发 | 资格通过，记录采用的凭证 ID |
| 在 900 重新发起 | `E_CREDENTIAL_EXPIRED`，不占用货物批次 |
| T 有效受托，先在块 850 下标 1 撤销，后在下标 2 试用 | `E_DELEGATION_REVOKED`。反序时先完成的合法交易仍有效 |
| 同一主体换用两种签名算法申请满足两名审批者 | 只计一个主体，独立批准数量不足，`E_APPROVAL_MISSING` |
