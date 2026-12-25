package codec

// 哈希用途标识。每种对象用不同的标识，保证一种对象的哈希
// 不会被当成另一种对象的哈希使用。
const (
	TagAddress = "rwa/v1/addr"
	TagTxID    = "rwa/v1/tx"
	TagWTx     = "rwa/v1/wtx"
	TagTxNode  = "rwa/v1/txnode"
	TagTxEmpty = "rwa/v1/txempty"
	TagBlock   = "rwa/v1/block"
	TagGenesis = "rwa/v1/genesis"
	TagValSet  = "rwa/v1/valset"
	TagCommit  = "rwa/v1/commit"
	TagSMTKey  = "rwa/v1/smt-key"
	TagSMTVal  = "rwa/v1/smt-val"
	TagSMTLeaf = "rwa/v1/smt-leaf"
	TagSMTNode = "rwa/v1/smt-node"
	TagAsset   = "rwa/v1/asset"
	TagDoc     = "rwa/v1/doc"
	TagPkg     = "rwa/v1/pkg"
	TagPkgWrap = "rwa/v1/pkg-wrap"
	TagPkgFile = "rwa/v1/pkg-file"
)

// 签名上下文字符串，对应 FIPS 204 和 FIPS 205 的 context 参数。
// 交易签名、共识投票和区块提议用不同的上下文，一种签名不能被拿去当另一种用。
const (
	CtxTx       = "rwa/v1/tx-sig"
	CtxVote     = "rwa/v1/vote-sig"
	CtxProposal = "rwa/v1/proposal-sig"
)
