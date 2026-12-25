package walletapp

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// 英文界面用的说明。
//
// 后台和节点的说明都是中文。english 按下面的对照表把一条说明换成英文，
// 输出时随中文一起给界面，界面按当前语言取用。生成说明的地方不用管语言。
//
// 表里没有的（多半是节点的内部错误）原样返回中文，不猜。

// messagesEN 的每一项是中文格式串和对应的英文。中文一侧与代码里的格式串逐字相同，
// 英文一侧用 {1}、{2} 引用第几个参数。参数本身也会再查一次表，所以包了几层的错误能逐层翻译。
var messagesEN = [][2]string{
	// 钱包后台
	{"节点返回错误：%v", "The node returned an error: {1}"},
	{"连不上节点：%v", "Can't reach the node: {1}"},
	{"无法连接节点", "Can't reach the node"},
	{"读取设置失败: %w", "Couldn't read the settings: {1}"},
	{"节点地址不能为空", "Enter a node address"},
	{"自动上锁时间必须在 0 到 1440 分钟之间", "Auto-lock must be between 0 and 1440 minutes"},
	{"没有指定账户", "No account was given"},
	{"本机没有账户 %q", "There is no account {1} on this computer"},
	{"口令至少 %d 个字符", "The password must be at least {1} characters"},
	{"已经有一个叫 %q 的账户", "There is already an account named {1}"},
	{"没有指定保存位置", "No location was given to save to"},
	{"%s 已存在，请换一个文件名", "{1} already exists. Choose another file name"},
	{"口令不对，或者密钥文件已损坏", "Wrong password, or the key file is damaged"},
	{"账户 %s 已上锁，请先输入口令解锁", "Account {1} is locked. Enter its password to unlock it first"},
	{"%q 不是地址，本机也没有叫这个名字的账户", "{1} isn't an address, and no account on this computer has that name"},
	{"账户 %s 还没有登记公钥", "Account {1} hasn't registered its public keys yet"},
	{"节点返回的公钥与地址不符", "The public keys returned by the node don't match the address"},
	{"高度 %d 时这张仓单还不存在", "This receipt didn't exist yet at height {1}"},
	{"仓单不存在。如果它刚签发，请等交易确认后再试", "Receipt not found. If it was just issued, try again once the transaction is confirmed"},
	{"请求不是合法的 JSON-RPC", "The request isn't valid JSON-RPC"},
	{"结果无法编码：%v", "The result couldn't be encoded: {1}"},
	{"参数格式不对：%v", "Invalid parameters: {1}"},
	{"没有 %q 这个方法", "There is no method {1}"},
	{"地址不能为空", "Enter an address"},
	{"名字不能为空，也不能超过 40 个字", "Enter a name of up to 40 characters"},
	{"备注不能超过 200 个字", "Notes can be up to 200 characters"},

	// 交易
	{"账户 %s 还没有登记公钥，请先登记", "Account {1} hasn't registered its public keys yet. Register it first"},
	{"这个账户已经登记过了", "This account is already registered"},
	{"收款方和金额都要填", "Enter both a payee and an amount"},
	{"金额写法不对：%v", "Invalid amount: {1}"},
	{"转账金额必须大于 0", "The amount must be greater than 0"},
	{"没有填持有人", "Enter a holder"},
	{"存证天数必须在 1 到 %d 之间", "Retention must be between 1 and {1} days"},
	{"没有填仓单资料", "Fill in the receipt's documents"},
	{"仓单资料不合规范：%v", "The receipt's documents aren't valid: {1}"},
	{"确认之后附件有改动，没有签名。请返回重新核对", "The attachments changed after you reviewed them, so nothing was signed. Go back and check again"},
	{"持有人还没有登记公钥，无法把资料授权给他", "The holder hasn't registered public keys yet, so the documents can't be shared with them"},
	{"资产 ID 无效", "Invalid receipt ID"},
	{"仓单已核销，不能再转让或核销", "This receipt has been redeemed and can't be transferred or redeemed again"},
	{"账户 %s 不是这张仓单的当前持有人", "Account {1} isn't the current holder of this receipt"},
	{"没有填受让人", "Enter a recipient"},
	{"不能把仓单转给自己", "You can't transfer a receipt to yourself"},
	{"受让人还没有登记公钥，不能接收仓单", "The recipient hasn't registered public keys yet and can't receive receipts"},
	{"不认识的交易种类 %q", "Unknown transaction kind {1}"},
	{"余额不足：这笔交易要 %s，账户里只有 %s", "Not enough balance: this transaction needs {1}, and the account has {2}"},
	{"保存资料包失败：%v", "Couldn't save the document package: {1}"},
	{"节点拒绝了交易：%s", "The node rejected the transaction: {1}"},
	{"提交交易时连接出了问题，无法确定节点是否已经收到：%v", "The connection failed while submitting, so it isn't certain whether the node received the transaction: {1}"},
	{"提交交易时连接出了问题，无法确定节点是否已经收到：%v。资料包保留在 %s", "The connection failed while submitting, so it isn't certain whether the node received the transaction: {1}. The document package was kept at {2}"},
	{"交易没有发出：写不了本机的活动记录：%v", "Not sent: couldn't write to this computer's activity record: {1}"},
	{"节点这次没有收下：%s。同一笔交易之前提交过，仍可能上链", "The node didn't accept it this time: {1}. The same transaction was submitted before and may still go on chain"},
	{"没有上链：它的序号已经被另一笔交易用掉", "Not on chain: another transaction used its nonce"},
	{"等了 %s，交易还没有确认", "The transaction still isn't confirmed after {1}"},

	// 审计、资料与证明
	{"交易尚未确认", "The transaction isn't confirmed yet"},
	{"仓单不存在", "Receipt not found"},
	{"资产 ID 和证据包文件必须给且只给一个", "Give either a receipt ID or an evidence file, not both"},
	{"证据包文件格式错误：%v", "The evidence file isn't valid: {1}"},
	{"取证据时出错：%v", "Couldn't collect the evidence: {1}"},
	{"核验失败：%v", "Check failed: {1}"},
	{"核验失败：证据包里高度 %d 的区块头与节点上的不同", "Check failed: the block header at height {1} in the evidence file differs from the node's"},
	{"节点 %s（证据刚从它取得，共 %d 个区块头）", "Node {1} (the evidence was just fetched from it, {2} block headers)"},
	{"节点 %s（%d 个区块头逐个比对一致）", "Node {1} (all {2} block headers match)"},
	{"%s。各步所在的区块头没有另外核对", "{1}. The block headers of the individual steps weren't checked separately"},
	{"状态根无效", "Invalid state root"},
	{"手工给出的状态根", "The state root you entered"},
	{"节点 %s 上高度 %d 的区块头", "Block header at height {2} on node {1}"},
	{"校验失败：%v", "Check failed: {1}"},
	{"校验失败：证据里的状态根与给出的状态根不同", "Check failed: the state root in the evidence differs from the one you entered"},
	{"校验失败：证明里的状态根与节点上高度 %d 的区块头不同", "Check failed: the state root in the proof differs from the node's block header at height {1}"},
	{"高度 0 没有区块头可比对，请给出创世状态根", "Height 0 has no block header to compare with. Enter the genesis state root"},
	{"资产 ID 和资料包文件至少给一个", "Give a receipt ID or a document package file"},
	{"本机没有这张仓单的资料包。资料包由发行人保存，可以请对方发一份过来", "The document package for this receipt isn't on this computer. The issuer keeps it, so ask them for a copy"},
	{"资料包读不出来：%v", "Couldn't read the document package: {1}"},
	{"账户 %s 不在这份资料包的授权名单里，解不开它", "Account {1} hasn't been granted access to this document package and can't open it"},
	{"账户 %s 不在这份资料包的授权名单里，不能替别人授权", "Account {1} hasn't been granted access to this document package, so it can't grant access to others"},
	{"资料属于链 %s，节点是 %s", "The documents belong to chain {1}, but the node is on {2}"},
	{"校验失败：状态证明不是这张仓单的", "Check failed: the state proof isn't for this receipt"},
	{"校验失败：状态证明未通过：%v", "Check failed: the state proof is invalid: {1}"},
	{"校验失败：高度 %d 时这张仓单还不存在", "Check failed: this receipt didn't exist yet at height {1}"},
	{"校验失败：资料与链上的承诺不一致，资料被改动过，或者不是签发时的那一份", "Check failed: the documents don't match the on-chain commitment. They were altered, or aren't the ones the receipt was issued with"},
	{"没有填要授权给谁", "Enter who to grant access to"},
	{"这个账户已经在授权名单里", "This account already has access"},
	{"账户和资产 ID 必须给且只给一个", "Give either an account or a receipt ID, not both"},
	{"节点返回的证明不是所问的那条记录", "The proof returned by the node is for a different record"},
	{"节点返回的证明未通过校验：%v", "The proof returned by the node is invalid: {1}"},
	{"没有指定证明文件", "No proof file was given"},
	{"证明文件格式错误：%v", "The proof file isn't valid: {1}"},
	{"证明文件格式错误：看不出它证明的是哪条记录", "The proof file isn't valid: it doesn't say which record it proves"},

	// 节点拒绝交易的原因（state、mempool）
	{"链 ID 与本链不符", "The chain ID doesn't match this chain"},
	{"交易超过字节上限", "The transaction exceeds the size limit"},
	{"手续费低于最低值", "The fee is below the minimum"},
	{"签名算法集合不符合该交易的要求", "The signatures don't match what this transaction requires"},
	{"%w：该仓单要求 %v", "{1}: this receipt requires {2}"},
	{"%w：至少 %d，实际 %d", "{1}: at least {2}, got {3}"},
	{"发送者地址与公钥不符", "The sender's address doesn't match its public keys"},
	{"转账金额必须为正", "The amount must be greater than 0"},
	{"发送者尚未登记公钥", "The sender hasn't registered its public keys"},
	{"账户已登记，公钥不可更换", "The account is already registered and its keys can't be changed"},
	{"余额不足", "Not enough balance"},
	{"金额溢出", "The amount overflows"},
	{"存证天数必须在 1 到 36500 之间", "Retention must be between 1 and 36500 days"},
	{"资产 ID 已存在", "The receipt ID already exists"},
	{"仓单已核销，不能再转移或核销", "The receipt has been redeemed and can't be transferred or redeemed again"},
	{"发送者不是仓单的当前持有人", "The sender isn't the current holder of the receipt"},
	{"接收方尚未登记公钥", "The recipient hasn't registered its public keys"},
	{"Nonce 不符：账户当前为 %d，交易为 %d", "Nonce mismatch: the account is at {1}, the transaction has {2}"},
	{"资产版本不符：仓单当前为 %d，交易签署的是 %d", "Version mismatch: the receipt is at {1}, the transaction was signed for {2}"},
	{"未知的交易类型 %d", "Unknown transaction type {1}"},
	{"第 %d 笔交易 %s 无效: %w", "Transaction {1} ({2}) is invalid: {3}"},
	{"交易已在交易池中", "The transaction is already in the mempool"},
	{"交易池已满", "The mempool is full"},
	{"Nonce 超出可排队的范围", "The nonce is too far ahead to queue"},
	{"该 Nonce 已有一笔交易在排队", "Another transaction with this nonce is already queued"},
	{"登记交易必须使用账户当前的 Nonce", "A registration must use the account's current nonce"},
	{"交易池已满，它前面的 Nonce 还空着，被能立即打包的交易挤出", "The mempool was full and an earlier nonce was still missing, so a transaction that was ready to include took its place"},
	{"它的 Nonce 已被另一笔上链的交易使用", "Another transaction on chain used its nonce"},
	{"交易曾进入交易池，后来被移出，没有上链：%v", "The transaction was in the mempool but was removed and isn't on chain: {1}"},
	{"打包时执行失败：%v", "It failed when a block was being built: {1}"},
	{"同一账户排在它前面的交易 %s 执行失败（%v），后面的交易一并移出", "An earlier transaction from the same account, {1}, failed ({2}), so the ones after it were removed too"},

	// 节点的 JSON-RPC
	{"无法连接节点 %s: %w", "Can't reach node {1}: {2}"},
	{"节点返回了无法解析的响应（HTTP %d）", "The node sent a response that couldn't be parsed (HTTP {1})"},
	{"结果无法解析: %w", "The result couldn't be parsed: {1}"},
	{"请求过于频繁", "Too many requests"},
	{"请求体过大或读取失败", "The request is too large or couldn't be read"},
	{"参数无效: %w", "Invalid parameters: {1}"},
	{"缺少参数", "Missing parameters"},
	{"未找到", "Not found"},
	{"内部错误", "Internal error"},
	{"该地址尚未登记公钥", "This address hasn't registered its public keys"},
	{"共识尚未启动", "Consensus hasn't started yet"},
	{"证明必须指明一个地址或一个资产 ID，且只能指明一个", "A proof must name either an address or a receipt ID, not both"},

	// 账户与密钥文件（wallet）
	{"不支持的口令派生算法 %q", "Unsupported key derivation {1}"},
	{"口令派生参数无效", "Invalid key derivation parameters"},
	{"账户名只能包含字母、数字、下划线和连字符，最长 32 个字符", "Account names can use letters, digits, underscores and hyphens, up to 32 characters"},
	{"口令不能为空", "Enter a password"},
	{"账户 %q 已存在", "Account {1} already exists"},
	{"密钥库里没有账户 %q", "There is no account {1} in the key store"},
	{"密钥文件 %q 格式错误: %w", "Key file {1} isn't valid: {2}"},
	{"密钥文件 %q 的版本或加密算法不受支持", "The version or cipher of key file {1} isn't supported"},
	{"密钥文件损坏", "The key file is damaged"},
	{"口令错误或密钥文件被改动", "Wrong password, or the key file was altered"},
	{"密钥文件内容损坏", "The contents of the key file are damaged"},
	{"密钥文件里的地址与私钥不符", "The address in the key file doesn't match its private key"},
	{"%q 既不是地址也不是有效的账户名", "{1} is neither an address nor a valid account name"},
	{"手续费估算没有收敛", "The fee estimate didn't converge"},
	{"手续费超出 64 位，无法表示", "The fee is too large"},

	// 资料包（material）
	{"资料不是合法的 JSON: %w", "The documents aren't valid JSON: {1}"},
	{"资料的 JSON 对象之后还有多余内容", "There is extra content after the JSON object"},
	{"资料的最外层必须是一个 JSON 对象", "The documents must be a JSON object"},
	{"资料不符合规则", "The documents don't follow the rules"},
	{"%w：嵌套超过 %d 层", "{1}: they are nested more than {2} levels deep"},
	{"%w：键 %q 出现了不止一次", "{1}: the key {2} appears more than once"},
	{"对象的键不是字符串", "an object key isn't text"},
	{"多余的 %q", "unexpected {1}"},
	{"资料规范化后为 %d 字节，超过上限 %d", "The documents take {1} bytes, over the limit of {2}"},
	{"资料嵌套超过 %d 层", "The documents are nested more than {1} levels deep"},
	{"资料里的数字必须是整数：%s 请改用最小单位或写成字符串", "Numbers must be whole: write {1} in a smaller unit or as text"},
	{"数字 %s 超出 64 位整数的范围", "The number {1} doesn't fit in 64 bits"},
	{"资料里有不支持的类型 %T", "The documents contain an unsupported type {1}"},
	{"资料不是规范编码: %w", "The documents aren't in canonical encoding: {1}"},
	{"资料的最外层不是对象", "The documents aren't an object"},
	{"资料里对象的键必须是字符串", "Object keys in the documents must be text"},
	{"盐应为 %d 字节，实际 %d", "The salt should be {1} bytes, got {2}"},
	{"资料包没有授权给这个账户", "This account hasn't been granted access to the document package"},
	{"资料包无法打开：密钥不对，或资料包被改动过", "The document package can't be opened: wrong key, or it was altered"},
	{"资料为空或超过长度上限", "The documents are empty or too long"},
	{"资料包至少要授权给一个账户", "The document package must be shared with at least one account"},
	{"账户 %s 已在授权名单里", "Account {1} already has access"},
	{"不支持的资料包版本 %d", "Unsupported document package version {1}"},
	{"资料包的链 ID 无效", "The document package has an invalid chain ID"},
	{"资料包的密文字段长度不对", "The encrypted fields in the document package have the wrong length"},
	{"资料包没有授权名单", "The document package has no access list"},
	{"资料包的授权条目长度不对", "An access entry in the document package has the wrong length"},
	{"资料包的授权名单有重复", "The access list in the document package has duplicates"},
	{"资料包内容格式错误: %w", "The contents of the document package aren't valid: {1}"},
	{"资料包里的盐长度不对", "The salt in the document package has the wrong length"},
	{"资料包的内容与它声明的承诺不符", "The contents of the document package don't match its stated commitment"},
	{"资料包文件格式错误: %w", "The document package file isn't valid: {1}"},
	{"%s 已存在: %w", "{1} already exists: {2}"},
	{"资料包的附件不全", "The document package is missing its attachments"},
	{"资料包里的附件与资料登记的个数不同", "The number of attachments in the document package doesn't match the documents"},
	{"资料包里的附件密钥长度不对", "The attachment key in the document package has the wrong length"},
	{"附件 %q 是空文件", "Attachment {1} is empty"},
	{"附件 %q 超过 %d MB", "Attachment {1} is larger than {2} MB"},
	{"附件的文件名 %q 不能用，请改名后再选", "The file name {1} can't be used. Rename the file and choose it again"},
	{"附件最多 %d 个", "You can attach up to {1} files"},
	{"附件合计超过 %d MB", "The attachments add up to more than {1} MB"},
	{"附件 %q 读不出来：%w", "Couldn't read attachment {1}: {2}"},
	{"附件 %q 不是普通文件", "Attachment {1} isn't a regular file"},
	{"资料里已经有 %s 这一项，它是留给附件清单的", "The documents already contain {1}, which is reserved for the list of attachments"},
	{"资料里的附件清单格式不对", "The list of attachments in the documents isn't valid"},
	{"有两个附件都叫 %q，请改名后再选", "Two attachments are named {1}. Rename one and choose it again"},
	{"附件 %q 与资料里登记的不一致", "Attachment {1} doesn't match the one recorded in the documents"},

	// 资料模板（doctemplate）
	{"不认识的资料模板 %q", "Unknown document template {1}"},
	{"%s 不是模板里的项目", "{1} isn't a field of the template"},
	{"%s 的每一项都必须是文字", "Every field in {1} must be text"},
	{"填了 %s，却没有填 %s", "{1} is filled in but {2} isn't"},
	{"%s 要写三个大写字母的货币代码，例如 USD", "{1} must be a three-letter currency code in capitals, such as USD"},
	{"没有填 %s", "{1} is missing"},
	{"%s 不能早于 %s", "{1} can't be earlier than {2}"},
	{"%s 必须是大于 0 的数，整数部分最多 15 位，小数最多 6 位", "{1} must be a number above 0, with up to 15 digits before the decimal point and 6 after"},
	{"%s 必须是大于 0 的整数，最多 15 位", "{1} must be a whole number above 0, up to 15 digits"},
	{"%s 不是有效的日期，要写成 2026-12-25 这样", "{1} isn't a valid date. Write it like 2026-12-25"},
	{"%s 不能填 %q，它不在可选的范围里", "{1} can't be {2}, which isn't one of the options"},
	{"%s 不能是空的，首尾不能有空白，中间不能换行", "{1} can't be empty, start or end with a space, or contain line breaks"},
	{"%s 超过了 %d 个字", "{1} is longer than {2} characters"},
	{"补充项目的格式不对", "The additional fields aren't valid"},
	{"补充项目 %q 出现了不止一次", "The additional field {1} appears more than once"},

	// 审计（audit）
	{"不支持的证据包版本 %d", "Unsupported evidence version {1}"},
	{"证据包里没有交易", "The evidence contains no transactions"},
	{"证据包里高度 %d 出现了两个不同的区块头", "The evidence has two different block headers at height {1}"},
	{"第 %d 步：%w", "Step {1}: {2}"},
	{"第 %d 步：交易带的签名是 %v，仓单要求 %v", "Step {1}: the transaction is signed with {2}, but the receipt requires {3}"},
	{"第 %d 步在链上的位置不在上一步之后", "Step {1} doesn't come after the previous step on chain"},
	{"状态证明的区块头不属于这条链", "The block header of the state proof isn't from this chain"},
	{"状态证明的高度早于最后一步", "The state proof is from before the last step"},
	{"状态证明未通过: %w", "The state proof is invalid: {1}"},
	{"状态证明显示该高度下仓单不存在", "The state proof shows that the receipt doesn't exist at that height"},
	{"证据包有 %d 步，链上的仓单已到版本 %d：历史不完整", "The evidence has {1} steps, but the receipt is at version {2} on chain: the history is incomplete"},
	{"由交易重建的仓单记录与链上的记录不同", "The record rebuilt from the transactions differs from the one on chain"},
	{"交易无法解码: %w", "The transaction couldn't be decoded: {1}"},
	{"交易不属于这条链", "The transaction isn't from this chain"},
	{"签名者公钥无效: %w", "The signer's public key is invalid: {1}"},
	{"给出的公钥与交易发送者的地址不符", "The public keys don't match the address of the transaction's sender"},
	{"%s 签名未通过: %w", "The {1} signature is invalid: {2}"},
	{"第一笔交易必须是签发", "The first transaction must be an issue"},
	{"这笔签发交易产生的不是这张仓单", "This issue transaction created a different receipt"},
	{"存证天数无效", "Invalid retention"},
	{"仓单历史里不应出现 %s 交易", "A {1} transaction doesn't belong in a receipt's history"},
	{"交易作用的不是这张仓单", "The transaction is for a different receipt"},
	{"仓单在上一步已经核销", "The receipt was already redeemed in the previous step"},
	{"发送者不是上一步之后的持有人", "The sender isn't the holder after the previous step"},
	{"交易签署的版本号是 %d，上一步之后应为 %d", "The transaction was signed for version {1}, but it should be {2} after the previous step"},
	{"仓单不能转给自己", "A receipt can't be transferred to its own holder"},
	{"区块头不属于这条链", "The block header isn't from this chain"},
	{"交易不在高度 %d 的区块里", "The transaction isn't in the block at height {1}"},
	{"取高度 %d 的区块头: %w", "Fetching the block header at height {1}: {2}"},
	{"取仓单历史: %w", "Fetching the receipt's history: {1}"},
	{"取交易 %s: %w", "Fetching transaction {1}: {2}"},
	{"交易 %s 无法解码: %w", "Transaction {1} couldn't be decoded: {2}"},
	{"取账户 %s 的公钥: %w", "Fetching the public keys of account {1}: {2}"},
	{"该高度之前没有这张仓单的交易", "There are no transactions for this receipt up to that height"},
	{"取仓单的状态证明: %w", "Fetching the receipt's state proof: {1}"},

	// 其他底层错误里用户可能碰到的（types、codec、crypto、smt）
	{"金额为空", "Enter an amount"},
	{"金额无效: %q", "{1} isn't a valid amount"},
	{"RWC 最多 6 位小数", "RWC amounts can have up to 6 decimals"},
	{"金额超出范围", "The amount is out of range"},
	{"地址无效: %w", "Invalid address: {1}"},
	{"codec: %w", "codec: {1}"},
	{"解码失败: %w", "decoding failed: {1}"},
	{"输入不是规范编码", "the input isn't in canonical encoding"},
	{"十六进制无效: %w", "invalid hex: {1}"},
	{"长度应为 %d 字节，实际 %d", "should be {1} bytes, got {2}"},
	{"crypto: %w", "crypto: {1}"},
	{"签名无效", "invalid signature"},
	{"smt: %w", "smt: {1}"},
	{"证明与状态根不符", "the proof doesn't match the state root"},
	{"证明为空", "the proof is empty"},
	{"证明显示键不存在", "the proof shows that the key doesn't exist"},
	{"证明显示键存在", "the proof shows that the key exists"},
}

type rule struct {
	re *regexp.Regexp
	en string
	// weight 是格式串里固定文字的长度。固定文字越多越具体，先匹配。
	weight int
}

var (
	verb = regexp.MustCompile(`%[a-zA-Z]`)
	han  = regexp.MustCompile(`\p{Han}`)
	slot = regexp.MustCompile(`\{\d\}`)
)

var rules = sync.OnceValue(func() []rule {
	out := make([]rule, 0, len(messagesEN))
	for _, m := range messagesEN {
		var pat strings.Builder
		pat.WriteString(`(?s)^`)
		rest, weight := m[0], 0
		for {
			at := verb.FindStringIndex(rest)
			if at == nil {
				break
			}
			pat.WriteString(regexp.QuoteMeta(rest[:at[0]]))
			weight += at[0]
			if rest[at[0]:at[1]] == "%d" {
				pat.WriteString(`(-?\d+)`)
			} else {
				pat.WriteString(`(.*?)`)
			}
			rest = rest[at[1]:]
		}
		pat.WriteString(regexp.QuoteMeta(rest) + `$`)
		out = append(out, rule{regexp.MustCompile(pat.String()), m[1], weight + len(rest)})
	}
	slices.SortStableFunc(out, func(a, b rule) int { return cmp.Compare(b.weight, a.weight) })
	return out
})

// english 把一条说明换成英文。本来就没有中文的、对照表里没有的，原样返回。
func english(msg string) string {
	if !han.MatchString(msg) {
		return msg
	}
	for _, r := range rules() {
		m := r.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		return slot.ReplaceAllStringFunc(r.en, func(s string) string {
			i, _ := strconv.Atoi(s[1 : len(s)-1])
			return english(m[i])
		})
	}
	return msg
}
