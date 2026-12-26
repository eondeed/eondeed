# B02 司法辖区配置与冲突处理草案

**研发草案 · 尚未实现。** 甲地 J-A、乙地 J-B、版本、角色及高度都是示例。v1.1 不核实法域，也不会返回下列错误。此设计只执行经过审批的确定条件。适用法解释、事实调查及冲突法判断由[合规框架](../compliance/framework.md)中的责任机构承担。

## 1. 适用范围从哪里来

对 WR-001，仓库 W 在甲地登记并保管 25 吨铜，甲在甲地，拟受让人乙在乙地。乙使用甲地网络或钱包界面不改变其证明的登记地。甲不能只填甲地来排除乙地的限制。

每种资产的 `classId, classVersion` 固定一组事实要求。仓单默认需发行主体登记地、仓储地、当前持有人及拟接收方登记地或居住地。签发时使用初始持有人，提货时加入指定提货人的地区，代办时加入受托人登记地或居住地。没有该角色的步骤省略其字段。初版仓单只支持一个已登记场所。多地登记或居住的主体须完整纳入已证明地区。补充操作地区、适用合同地等须经对应类别的适用性评审，不能从节点 IP 推定。

```text
Fact = [subjectId, factKind, sortedJurisdictionIds,
        credentialId, validFrom, validUntil]
J = 协议必选地区 ∪ 本操作所有必需事实中的地区 ∪ 发行人签发时及本次追加地区
```

上述是逻辑视图。地区代码为大写 ASCII 字母、数字或连字符组成的 1–32 字节标识，按规范编码字节升序去重。事实由[身份与资质草案](identity.md)的获授权核验方签发，并经状态登记。发行人可提供原件，不能自行替代独立资质证明。凭据须覆盖完整事实集合。出现两份相斥的唯一事实时拒绝，不能选择较宽松的一份。缺少必需事实时即使 `J` 中已有其他来源也不得继续。

协议维护可信事实来源和地区代码表，按网络与类别版本发布，避免让某地区配置自行决定用哪个机构识别该地区。主体资料发生变化后，核验方撤销旧凭据并按新事实签发，保留变更高度和原始证据。节点不得在区块执行期间请求外部网站。

从 A09 的 `Credential` 派生 Fact。`factKind` 取下表的 `kind`，`factCode` 与 `jurisdictionId` 均须有值。主体由操作参数和已确认状态确定。

| 事实来源 | kind | factCode | 取值与检查 |
|---|---|---|---|
| 发行机构、企业持有人或受托人 | `REGISTRATION` | `REGISTERED` | 发给该机构的登记地证明，对应主体类型 `ORG` |
| 个人持有人或受托人 | `RESIDENCE` | `RESIDENT` | 发给该个人的居住地证明，对应主体类型 `PERSON` |
| [A11 仓单扩展](warehouse-receipt.md)的 `extension.storageSiteId` | `STORAGE_SITE` | `STORAGE` | 初版场所主体就是 W，与登记地证明分开。只接受单个地区代码 |

登记地或居住地的 `jurisdictionId` 可以是单个地区，或协议预先登记的完整地区集合代码。`SET-` 前缀保留给集合，展开为非空、有序、去重的单地区列表，不允许嵌套或原地修改。核验机构须有覆盖全部成员的权限。若同一主体有两种相斥的有效类型证明，或同一唯一事实的有效凭据展开结果不一致，返回 `E_RULE_CONFLICT`。不能把两个不同的单地声明临时拼成一份完整证明。

## 2. 配置记录

拟议主键为 `[jurisdictionId, classId, jurisdictionVersion]`。按下表从上到下排列字段，沿用[版本草案](versioning.md)的确定性编码。版本是正 uint32，高度是正 uint64，摘要为 48 字节。区间含起点、不含终点。可选字段用 `[]` 或 `[值]` 表示。

| 字段 | 内容与约束 |
|---|---|
| `jurisdictionId, classId, jurisdictionVersion` | 地区、类别、递增版本号，已发布版本不得覆盖 |
| `validFrom, validUntil` | 原则上按批准记录预设的高度生效，结束大于开始。仅接受[治理](governance.md)授权的决定 |
| `basisHash, reviewRefHash` | 法源清单和适用意见的承诺。链外档案含条款原文、有效日、解释者和复核期限 |
| `actions` | 按操作码排序。单项为 `[op, allowed, requiredClaims, receiverKinds, approvalMin, restrictions]`。缺项默认禁止 |
| `trustedIssuers` | 按凭据种类列出有权核验的主体 ID，须落在协议许可范围内 |
| `exceptionKinds` | 明列允许例外审核的地区附加要求，空集合表示无例外 |

`requiredClaims` 为排序后的 `[role, credentialKind]` 对，和本行 op 组成 A08 的 Claim。`trustedIssuers` 的单项为 `[credentialKind, attestorIds]`，各集合按 A06 排序。对同一角色的同一凭据要求，按协议、要求该凭据的各地和发行方许可范围取签发者交集，交集为空即冲突。不同凭据种类可由不同获授权机构签发。`receiverKinds` 是允许的受让主体类型集合，元素限 `ORG`、`PERSON`，没有接收方的操作填空且不取交集。`approvalMin` 是独立审批主体数下限。`restrictions` 仅引用[原生规则](asset-policies.md)认识的条件，未知字段、重复条目和无法表示的条件阻止配置发布。若当地要求原件只能留存在特定范围且现有技术无法满足，应停止该业务接入，不能以一个布尔值代替实际数据控制。

使用 A06 的 `D` 和集合编码，配置正文 `policy` 按上表字段直接展开为一个数组。批准记录的 `decisionId` 作为生效元数据单独存放，避免摘要引用自身。供 A08 使用的地区引用如下。

```text
contentHash = D("rule-record", [policy, exceptionDecisionIds])
ref = [jurisdictionId, jurisdictionVersion, contentHash]
```

`exceptionDecisionIds` 只取匹配本次操作、主体和资产的已生效例外决定，按编码排序，缺省为空数组。`restrictions` 使用 A08 的 `[allowDelegation, requireReview, offerTTL, pickupTTL, minRetentionDays]`，范围与合并方式同 A08。受让方类型约束在签发、发出要约和接受时分别检查。为与初版操作匹配，`approvalMin` 只取 0 或 1，表示独立复核人下限。只有 `ISSUE`、`ACCEPT`、`REQUEST_PICKUP` 可填 1，作用与 `requireReview=true` 相同。两者同时要求时仍只需一次独立 `REVIEW` 批准。所需复核不消除业务主体本人的授权。更高门槛须另行升级。

## 3. 执行与失败顺序

在高度 `h` 的块前先应用已排定的规则。按交易顺序读取当前有效的主体、授权、凭据与资产状态。按下列次序判定需全量校验的地区子流程，同一步按地区规范序处理，同一地区的多项凭据要求按 A09 的 Claim 规范序检查。取消未成交要约、登记风险、追加限制或提交争议等保护操作按 [A08](asset-policies.md) 的特例处理，不纳入地区及发行配置。通用交易校验与资产状态校验仍由[生命周期草案](asset-lifecycle.md)定义。

1. 检查角色、代表权限和事实来源。按 A09 筛选用途、范围和签发人后无匹配证明为 `E_CREDENTIAL_MISSING`。有匹配但全部无效时按撤销、到期、尚未生效的优先顺序分别返回 `E_CREDENTIAL_REVOKED`、`E_CREDENTIAL_EXPIRED`、`E_CREDENTIAL_NOT_YET_VALID`。
2. 构造 `J`，逐地查找唯一有效记录。地区不明、类别未覆盖、版本空档或无可用配置返回 `E_JURISDICTION_MISSING`。合法后继版本自生效起截断前一版的适用期，保留原始正文和替代依据。截断后同一地区同一类别同一高度命中多个版本返回 `E_RULE_CONFLICT`，不能按最高版本猜测。发布时即应拒绝重叠区间。
3. 合并协议底线、类别约束、各地配置与发行方有效限制。禁令取并集，许可类型取交集，必需凭据及审批角色取并集，人数下限取最大值。任一明确禁止的操作返回 `E_FORBIDDEN`。允许集合为空或必要条件互斥返回 `E_RULE_CONFLICT`。发行人不能关闭资格检查、降低门槛或覆盖限制。
4. 用排序后的地区和版本、配置内容摘要及有效例外引用参与本次 `rulesHash` 计算，按[原生规则](asset-policies.md)核对签名承诺。不匹配返回 `E_RULES_CHANGED`，客户端须按新规则复查意向并重新签署。签发快照 `issueRulesHash` 保持不变。
5. 逐项检查本操作所需资格和授权。使用第 1 步的凭据错误，受让类型不符返回 `E_FORBIDDEN`。将合并后的批准要求交回 A10，在签名和业务条件检查后校验，缺少批准报 `E_APPROVAL_MISSING`。拒绝不能变更持有人、版本、待办、额度或消耗审批。拒绝尝试在经办系统留痕，不能当作已确认交易。

## 4. 四份可复核输入

取 `h=1200`，WR-001 已由甲在 1,190 发出 `OFFER`，资产版本 1，乙尝试 `ACCEPT`。假定要约在 1,230 到期。各行分别设置交易前状态，除变动项外，签名、资料交接、委托与审批均满足本次输入。J-A 版本 3 有效区间为 `[1100,1500)`，J-B 版本 7 为 `[1150,1400)`，两地均允许企业接收。甲地要求仓库资质，乙地要求企业受让资格。示例中的乙为企业。

以接受操作为例，甲地的必要项为 `[34,"ISSUER","WAREHOUSE_LICENSE"]`，乙地为 `[34,"RECEIVER","HOLDER_ELIGIBLE"]`。前者指向资产中的 W，后者指向待办的 toId。两地 `receiverKinds` 均为 `["ORG"]`。节点仍需取协议、签发快照和现行发行配置的交集。

| 输入差异 | 执行结果 | 谁处理、复核什么 |
|---|---|---|
| 乙地认可的核验机构签发资格，`validUntil=1201` | 采用 A3 与 B7，乙成为持有人，版本 2，清除转让待办 | 双方核对已确认交易、两地版本和资格凭据 |
| 仅将乙受让资格的 `validUntil` 设为 1,200，地区事实另有有效凭据 | `E_CREDENTIAL_EXPIRED`，甲仍持有 | 核验机构复审乙的原件，乙取得新凭据后重新核对待办期限 |
| 保留乙地事实，移除 J-B 的覆盖版本 | `E_JURISDICTION_MISSING`，不采用甲地单方许可 | 乙地审批机构核对当地法源与生效记录，无可用版本则暂停办理 |
| 对照环境中 A3 仅允许企业，B7 仅允许个人 | `E_RULE_CONFLICT`，无可接收主体类型 | 两地法务分别出具意见。更正错误配置或终止交易，任何一方不得越权放宽 |

第三、四行只测接受步骤的防护，不代表在缺配置或冲突条件下能够成功发出要约。同一网络不能重写 B7。若在发出要约后到接受前 B8 生效，即使乙仍合格，也必须按新规则重新收集必要批准并签署接受操作，不能替换已签交易中的摘要。要约内容和期限不变。

## 5. 例外与重审

例外仅适用于当地配置显式允许替换的附加证据，如接受另一种经核准的登记证明。`exceptionKinds` 的每一项为 `[exceptionKind, role, requiredKind, alternateKind]`，只影响本地新增的该角色单项要求。例外正文按 `[caseId, assetId, op, subjectId, jurisdictionId, jurisdictionVersion, exceptionKind, alternateCredentialId, evidenceRef, validFrom, validUntil]` 编码。只在该版本和区间内验证指定替代凭据，须满足同样的可信来源和有效性检查。经本地法务和业务联合审查，由地区决定记录引用，节点仅检查既定的替代证明类别。不得豁免协议必需凭据、其他地区的要求、已撤销权限或法定禁止事项。配置未实现替代分支时一律拒绝。

地区责任人应在法规变更、经营地变化、争议或审批到期时重审。法律日历与区块高度独立，若外部义务已先行变化，机构须先暂停相关服务并按[紧急决策](governance.md)办理。历史交易按原高度复核，导出当时事实来源、配置及决定，详见[跨版本审计](audit-history.md)。事后新规是否要求线下补救另行评估。
