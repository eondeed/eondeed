# 恒契链规范与阅读索引

**当前可运行的是仓单测试链。** 恒契链的目标是以电子仓单为首个场景的通用 RWA 公链。拟议架构以原生操作和受限规则配置扩展资产类别。本文按可验证的现状、研发草案和历史资料组织，最后核对日期为 2026-12-26。

[技术白皮书](whitepaper.md) · [路线图](roadmap.md) · [版本与迁移](releases.md) · [中文开发者站](https://docs.eondeed.com/zh/) · [English](https://docs.eondeed.com/en/)

## 按任务阅读

| 你要做什么 | 从这里开始 | 应能核对的结果 |
|---|---|---|
| 评估合作或试点 | [白皮书](whitepaper.md) → [机构职责](compliance/framework.md) → [主网准备条件](mainnet/readiness.md) | 谁核实库存，什么证据足以签发或放货，哪些条件尚缺 |
| 接入现行网络 | [开发者站](https://docs.eondeed.com/zh/) → [版本记录](releases.md) → [交易路径](core/architecture.md) | 选对网络和 SDK，跟踪一张仓单到核销 |
| 实现节点或客户端 | [协议规格](02-协议规格-v1.1.md) → [逐节测试](core/conformance.md) | 编码、手续费、签名、状态根、确认和重放一致 |
| 审核一笔业务 | [信任与隐私](core/trust-and-privacy.md) → [独立核验](core/evidence.md) | 分清签名授权、已确认状态、资料一致和实物交付 |
| 设计新资产 | [版本生效](drafts/versioning.md) → [资产模型](drafts/asset-model.md) → [操作及规则](drafts/asset-policies.md) | 判断只需新模板、配置新类别，还是必须升级协议 |

## 版本和术语

| 维度 | 现行解释 |
|---|---|
| 文档版号 | v1.1 是[现行规格](02-协议规格-v1.1.md)的文档版本。旧前言沿用 M2 时期描述，正文后来加入 M3 多节点规则与工具。里程碑依据[开发记录 §§4–7](03-开发方案.md)，本轮已修订前言 |
| 交易格式 | 正文版本 1，仅 REGISTER、PAY、ISSUE、TRANSFER、REDEEM 五种。仓单策略版本 1。未来的交易格式 2 尚未生效 |
| 资产版本 | 一次签发的唯一资产 ID 与纸面编号分开。签发版本为 0，每次转让或核销加 1。账户 Nonce 对应发送顺序 |
| 交易标识 | 交易 ID 按正文计算，供查找、去重。WID 还覆盖签名，供交易根和包含证明使用 |
| 资料格式 | 仓单模板 `eondeed/warehouse-receipt/1` 由客户端检查。资料包无附件为格式 1，有附件为格式 2。包格式 2 与拟议交易版本 2 相互独立 |
| 网络与发行 | 自建链取本链创世文件。演示网 `eondeed-testnet-1` 需再核创世哈希。节点实现基线为 [9a7ff1b](https://github.com/eondeed/eondeed/tree/9a7ff1b)，站点 SDK 为 0.1.1。部署提交待核实 |

**取证顺序。** 现行规则以规格和对应版本执行测试相互核对。两者不一致时记录输入、块高、版本和差异，暂停依赖争议行为的接入。查询服务只报告其本地视图。草案中的“必须”“拒绝”描述候选实现的验收条件，不给当前运营者或资产发行人增加权限。

## A 组 · 核心协议和资产标准

首轮评审先对齐 A02–A05 的现状，再按 A06–A12 推演 WR-001，最后用 A13、A14 检查两个版本能否分别留证和复核。A01 即本索引。

| 编号与文档 | 状态 | 评审焦点 |
|---|---|---|
| A02 [系统架构与交易路径](core/architecture.md) | 现行 | 参与者、确认、索引、放货 |
| A03 [信任假设、密钥与隐私](core/trust-and-privacy.md) | 现行 | 同账户双算法、资料接收人与保管责任 |
| A04 [协议规格 v1.1](02-协议规格-v1.1.md) | 现行 | 编码、状态、共识、网络、资料和审计的 19 节规则 |
| A05 [实现一致性与测试样例](core/conformance.md) | 已复核 | 固定向量、负例、Go 与 SDK 互操作 |
| A06 [版本生效与历史兼容](drafts/versioning.md) | 草案 | 激活边界、旧交易和存量仓单 |
| A07 [通用 RWA 资产模型](drafts/asset-model.md) | 草案 | 权利、类别、实例、计量、映射 |
| A08 [原生操作与配置规则](drafts/asset-policies.md) | 草案 | 选项、禁令、组合与执行时校验 |
| A09 [身份、机构资质与授权](drafts/identity.md) | 草案 | 凭证范围、委托、失效和撤销 |
| A10 [生命周期与异常处置](drafts/asset-lifecycle.md) | 草案 | 状态转移、并发与限制 |
| A11 [电子仓单业务规范](drafts/warehouse-receipt.md) | 草案 | 库存占用、原件交付和提货角色 |
| A12 [支付、提货与失败处理](drafts/settlement.md) | 草案 | 收款、转让、出库回执及异常 |
| A13 [现行证据包与独立核验](core/evidence.md) | 现行 | 原件、历史、截止根和独立区块头 |
| A14 [跨版本审计与证据留存](drafts/audit-history.md) | 草案 | 历史规则与审计材料可追溯性 |

## B 组 · 机构与网络

- B01 [全球合规与机构职责](compliance/framework.md)是评估框架。B02 [司法辖区配置与冲突](drafts/jurisdictions.md)和 B03 [托管、资料保管与授权恢复](drafts/custody.md)是草案。示例地区不对应真实司法辖区。
- B04 [主网验证者与共识](drafts/validators.md)、B05 [费用、奖励与经济模型](drafts/economics.md)、B06 [治理与紧急决策](drafts/governance.md)、B07 [升级、迁移与兼容发布](drafts/upgrades.md)均区分基线和候选机制。
- B08 [性能、容量与复现实验](research/performance.md)记录实验条件和局限。B09 [主网准备条件与风险评审](mainnet/readiness.md)列出责任与缺证项。实验结果不代表主网已就绪。

## C、D 组 · 接入与发布

[独立文档仓库](https://github.com/eondeed/docs)维护中文与英文。站点提交 [2833b81](https://github.com/eondeed/docs/commit/2833b81dabc95182d20c37b2721d64b9e41e3d8f) 包含以下主题。站点发布和节点版本分开确认。

| 接入任务 | 主题与路径 |
|---|---|
| 选择环境与客户端 | C01 网络 [networks](https://docs.eondeed.com/zh/networks/)、C02 入门 [quickstart](https://docs.eondeed.com/zh/quickstart/)、C03 钱包与 CLI [wallet-cli](https://docs.eondeed.com/zh/wallet-cli/) |
| 运行 WR-001 | C04 SDK [sdk](https://docs.eondeed.com/zh/sdk/)、C05 仓单 [receipts](https://docs.eondeed.com/zh/receipts/) |
| 接口与类型 | C06 节点 [rpc](https://docs.eondeed.com/zh/rpc/)、C07 HTTP 与事件 [http](https://docs.eondeed.com/zh/http/)、C08 类型 [reference](https://docs.eondeed.com/zh/reference/) |
| 审计与机构接入 | C09 历史核验 [audit](https://docs.eondeed.com/zh/audit/)、C10 机构对账 [institutions](https://docs.eondeed.com/zh/institutions/) |
| 运维 | C11 自建链与跟随节点 [nodes](https://docs.eondeed.com/zh/nodes/)、C12 服务运维 [operations](https://docs.eondeed.com/zh/operations/)、C13 恢复 [recovery](https://docs.eondeed.com/zh/recovery/) |
| 支持 | C14 生态 [ecosystem](https://docs.eondeed.com/zh/ecosystem/)、C15 常见问题 [faq](https://docs.eondeed.com/zh/faq/) |

D01–D03 对应白皮书、路线图和版本记录。D04 是[中文入口](../README.zh-CN.md)和[英文入口](../README.md)，D05、D06 对应[独立站首页](https://docs.eondeed.com/zh/)与[维护指南](https://github.com/eondeed/docs/blob/main/README.zh-CN.md)。按主题计数，双语页面共用编号。

## 历史依据

[原方案 v1.0](00-原方案-v1.0.md)保留最初目标和里程碑。[方案评审](01-方案评审.md)说明取舍。[开发记录](03-开发方案.md)保留实验与各轮修订。旧排期、曾拟采用的开放质押以及当时尚未开发的浏览器，按[路线图](roadmap.md)分别核对。
