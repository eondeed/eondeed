# B06 治理、提案与紧急决策草案

**研发草案 · 交易格式 v2。** 以下席位、门槛、高度和操作码是供独立实现对照的候选规则，尚未在任何网络生效。v1.1 只有固定验证者集合的区块确认，未提供持币治理、在线调费或地区审批接口。首次上线这套能力的特殊步骤见[升级草案](upgrades.md)。

## 1. 哪些事由谁决定

[以太坊治理](https://ethereum.org/governance/)通过链下协商推进提案、评审、排期和网络激活。[XRPL 修正案](https://xrpl.org/docs/concepts/networks-and-servers/amendments)区分代码支持与可信验证者持续支持后的启用，并说明旧节点的停用边界。[费用投票](https://xrpl.org/docs/concepts/consensus-protocol/fee-voting)另有规则。恒契链拟分开保存**授权决定**和**实际生效记录**。发布软件、签署提案、持有 RWC、投票确认区块均不单独改变协议。

| 决定类别 | 可提交方及评审材料 | 示例决定权限 | 谁执行、谁监督 |
|---|---|---|---|
| 区块确认 | 验证者按有效规则提议区块 | 当期总权重严格超过 2/3 的同轮同块预提交 | 节点重放，独立跟随者核对证书。此行不走提案 |
| `PROTOCOL`、`VALIDATORS`、`FEES` | 已登记的协议维护、运营或经济评估主体提交兼容性、集合或预算材料 | 系统席位 5 席中至少 4 个不同主体直接批准 | 节点按高度执行，独立实现和审阅者核验状态根及经济结果 |
| `REGION`、`EXCEPTION` | 本地区登记的政策维护人提交法源、适用范围和复核记录 | 本地区 3 席中至少 2 席，须含法务和业务各一，不能替其他地区批准 | 节点按[地区规则](jurisdictions.md)解释，属地合规负责人及外部审阅方追踪 |
| `ISSUER` | 发行主体只可提交自己的类别配置及影响清单 | 该发行机构登记的业务和合规两名独立主体共同批准 | 节点执行[发行约束](asset-policies.md)，持有人及审计方核对签发快照 |
| 紧急暂停 | 相应范围的受理机构提交事件依据及止损范围 | 使用对应行相同门槛，不因紧急降低人数 | 节点仅暂停指定的新业务，独立审阅方复核结束高度与后续处置 |

席位表按 `[scope, rosterRevision, validFrom, validUntil, seats]` 记录，`seats` 是互异的 `[subjectId, role]` 集合。范围 `scope=[kind,ownerId?,classId?,jurisdictionId?]` 必须与目标匹配。系统角色为 `SYSTEM`，地区为 `LEGAL`、`BUSINESS` 或 `REVIEWER`，发行方为 `ISSUER_OPS`、`ISSUER_COMPLIANCE`。席位表、可提交主体和执行记录人名单由启动配置明确。首版不开放在线更替席位。后续增加该能力须经原权限层决议，不得自行增补本次表决人。

同一决定中，提案人与批准人分离，批准角色一人只算一次。利益冲突者回避但不降低门槛。席位不足时不得以节点多数或余额补足。成员独立性及利益申报由治理秘书处留存链外材料，节点按授权表和主体 ID 检查。

## 2. 记录和交易

遵守 [A06](versioning.md) 的编码与 [A09](identity.md) 的主体校验。规范记录中的版本、摘要和区间依其定义。提案正文引用的目标配置不含派生决定 ID。审批人签名覆盖同一意向，不能拿另一网络、另一版本或另一种结果的批准套用。

```text
Proposal = [kind, scope, rosterRevision, previousHash, changeBytes,
            evidenceHash, reviewUntil, decideUntil, activationHeight]
proposalId = SUBMIT_PROPOSAL 的 txid
intentHash = D("gov-intent", [genesisHash, proposalId, D("proposal",Proposal),
              outcome, rationaleHash, rulesHash])
decisionId = RECORD_DECISION 或 EMERGENCY_HALT 的 txid
```

`scope` 中的 kind 必须与 Proposal.kind 一致。系统类其余三项缺省。地区类指定 classId 和 jurisdictionId，发行类指定 ownerId 和 classId。`changeBytes` 为该类型目标正文的规范编码字节串。调费取 [FeePlan](economics.md)，成员取 [SetPlan](validators.md)，发行取 IssuerPolicy，地区取 policy 或例外授权正文。协议升级取 [B07](upgrades.md) 的 ReleasePlan。`previousHash` 引用该范围前一有效正文的 `D("change",记录)`，首次为 48 个零字节。证据与理由摘要指向归档版本，保密原件按权限提供。目标正文的 activationHeight 或 validFrom 必须与 Proposal 的 activationHeight 相同。议案内容变动须另提新案。

| 编号和操作 | 载荷及权限 | 成功效果 |
|---|---|---|
| 56 `SUBMIT_PROPOSAL` | `C(Proposal)`，授权提案人用已登记账户 ML-DSA-44 签名，仅提交供审议 | 写入提案和审查窗口，取得 proposalId，不改变费率或业务规则 |
| 57 `RECORD_DECISION` | `C([proposalId,outcome,rationaleHash,approvalIds])`，本范围登记的执行记录人提交，outcome 为 `APPROVE` 或 `REJECT` | 校验审批后记录决定，批准则预定 H，否决则结案 |
| 58 `CANCEL_PROPOSAL` | `C([proposalId,rationaleHash,approvalIds])`，未决定前由原提案人直接撤回，已批准后由记录人持同门槛 `CANCEL` 批准提交 | 记录撤回或撤销，未消费的原意向批准不得用于新案 |
| 59 `EMERGENCY_HALT` | `C([halt,rationaleHash,approvalIds])`，对应范围记录人提交，须已取得暂停批准 | 写入带自动截止高度的暂停决定。不能改余额、提货回执、已确认区块或成员名单 |

57–59 使用已登记账户的双算法签名，审批人须用各自的 `54 APPROVE`，不可委托。此处的 `rulesHash` 是相应决定交易按 A08 计算的协议及紧急措施组合，决定记录人没有额外一票。审批 ID 规范排序，逐份核对意向、角色、有效区间、撤销、消费记录和当前席位。短缺报 `E_APPROVAL_MISSING`，重复使用报 `E_APPROVAL_USED`。无权操作报 `E_FORBIDDEN`。决定前的撤回要求 approvalIds 为空。已批准后的取消使用原 proposalId 与 Proposal，outcome 改为 `CANCEL`。

成功的链上操作分别收费、消耗发送者一次 Nonce，原子写入用到的批准消费标记和事件 `[txid,scope,proposalId?,outcome,height,index,evidenceHash]`。撤销等动作使用其理由摘要作事件证据。审批人前期独立发出的交易已单独计费。失败动作不改变提案、额度、批准消费标记、余额或 Nonce。60–63 暂不分配。

## 3. 从提案到激活

1. **初审与异议。** 在高度 P 提交，要求 `P < reviewUntil < decideUntil ≤ H`。新请求须载明前序、适用网络、变更前后值、测试和迁移结果。利益相关方在审查期向登记渠道提出异议，秘书处逐项登记证据、回应和未决风险。形成公开可核对的结论摘要后再收集批准。实质更改必须重新审查。
2. **决定。** 决定高度 D 满足 `reviewUntil ≤ D < decideUntil`。检查席位版本及前序未变、权限、门槛、对应正文的限制和激活条件。批准要求 `H ≥ D + 10`。过早为 `E_DECISION_EARLY`，延后不足为 `E_NOTICE_SHORT`，过期为 `E_PROPOSAL_EXPIRED`。无人提交合格决定时到期自动失效，不能推定同意。否决需要相同门槛的否决意向。
3. **锁定。** 同一目标只允许一项已排期变更。前序或席位已变报 `E_PROPOSAL_STALE`，排期冲突报 `E_SCHEDULE_CONFLICT`。跨范围组合须同时满足各自决定，不能用发行方的同意替代地区批准。没有原子组合支持时须分阶段上线，每阶段可独立保持限制。
4. **撤销。** 未决定的提案只在 decideUntil 前允许撤回。已否决、已撤回、已撤销或已执行的记录均已结案，不得再次决定或取消，重复请求报 `E_PROPOSAL_CLOSED`。普通排期最晚可在 H−1 由原权限层批准撤销，集合交接因前一块要承诺下一集合，最晚为 H−2。超期报 `E_CHANGE_LOCKED`。已消费的批准记录永久保留，审批人在 D 后离岗不撤销原决定。
5. **生效。** H 块前依据 H−1 确认状态检查排期、未撤销和目标前序，再执行确定性变更并记实际高度和结果。出现相互矛盾的已批准记录时停在最后可验证高度，转入升级异常程序。生效后只能另提变更，不能删除旧决定。

## 4. 紧急路径

`halt=[caseId,scope,rosterRevision,operations,start,end,evidenceHash]`。暂停意向为 `D("gov-halt",[genesisHash,halt,rationaleHash,rulesHash])`。caseId 为非零 48 字节唯一值，scope 只取 `PROTOCOL`、`REGION` 或 `ISSUER` 对应范围，operations 为操作号的非空集合。`start=D+1`，`start < end ≤ start+100`。错过目标块须重新收集批准。限本范围的 `ISSUE、OFFER、ACCEPT、REQUEST_PICKUP` 子集，超范围或时长越界报 `E_HALT_SCOPE`。同一范围有生效或排期待生效的暂停时拒绝重叠申请。

生效的暂停以 `[decisionId,1,D("rule-record",halt)]` 加入 A08 的 emergencyRefs。按执行范围匹配，全网取 PROTOCOL，地区取适用地区与类别，发行取发行人及类别。未指向资产的管理交易只取协议级暂停引用。

从 start 起命中暂停的操作报 `E_HALTED`。历史查询、撤销代表授权、记录争议、取消未成交要约、核实在途出库和已发生事实的留痕继续按各自规则进行。暂停不延长既有待办期限。到 end 自动失效，恢复正常资格检查。不得自动续期。必须持久改变限制时另提普通决定。事故发生至决定生效期间，机构可立即停止自己的受理服务，不能声称全网已停止。若网络无法确认区块，链上暂停也无法生效。

## 5. 两项演练与公开记录

| 演练 | 提交与评审 | 决定及执行 | 独立复核 |
|---|---|---|---|
| 基础费从 1,000 改为 1,500 个最小单位 | 经济评估方提交费用、预算和钱包边界报告。P=1,150，审查至 1,180，决定截止 1,191 | D=1,190 收足 4 席批准，H=1,200 生效。仅 3 席时不排期，1,191 起失效 | 用同长度支付交易核对新旧最低费，检查 H 前后状态根与提议者入账 |
| 甲地仓库新增签发资质要求 | 甲地政策维护人提交适用依据与凭据签发人名录。W 提交对既有仓单的影响意见 | 当地法务与业务分别批准才可排期。W 无权自行放宽。若双方批准否决，原配置继续 | 审计方在新高度分别提交有证、无证场景作离线重放，核对历史签发按旧配置验证 |

公开索引至少按网络及提案 ID 列出类型、摘要、审查窗口、利益回避、异议处理摘要、决定及其依据、预定与实际生效高度、取消或到期结果、关联软件和复核报告。原始资质、事故详情及未公开的个人信息按[资料留存规则](audit-history.md)受控提供。正式启用前仍须确认席位产生与更替、监督独立性、公告实际时长和停链时的合法决策程序。
