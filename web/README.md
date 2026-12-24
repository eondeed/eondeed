# EonDeed 的图形界面

这里有两个应用：区块浏览器和桌面钱包。它们共用一套类型（`packages/sdk`）和一套组件（`packages/ui`）。

```
packages/sdk      类型、浏览器接口的客户端、金额和哈希的格式化
packages/ui       设计令牌和共用组件
apps/explorer     区块浏览器（Vite + React）
apps/wallet       钱包界面（Vite + React）和 src-tauri/ 里的 Tauri 外壳
```

颜色只有一条规则：青色是 ML-DSA-44 签名，靛蓝是 SLH-DSA 签名。单签仓单只有青色，双签仓单两种都有。

## 准备

需要 Node 22、pnpm 10、Go；打钱包的包还需要 Rust。

```bash
pnpm install
```

## 区块浏览器

浏览器前端从 `rwascan` 读数据，`rwascan` 再去跟随节点。节点不需要任何改动。

不起节点，只看界面（数据是编的，页面顶上有“演示数据”的提示）：

```bash
pnpm dev:explorer:mock
```

接真的节点：先在仓库根目录起 `rwascan`，再起前端。多个节点用逗号隔开，第一个用来建索引，全部都会出现在“节点”页。

```bash
go run ./cmd/rwascan --rpc http://127.0.0.1:8545
```

```bash
pnpm dev:explorer
```

演示时不想开两个进程，可以先打包，再让 `rwascan` 直接提供页面：

```bash
pnpm --filter @eondeed/explorer build
```

```bash
go run ./cmd/rwascan --rpc http://127.0.0.1:8545 --static web/apps/explorer/dist
```

然后打开 <http://127.0.0.1:8088>。

## 钱包

钱包分三层，密钥只在最里面一层：

```
界面（WebView）       不能联网，不能读写文件，只能调外壳的四个命令
   ⇅ Tauri IPC
外壳（Rust）          启动并看管钱包后台，来回转发消息，弹选文件的对话框
   ⇅ 标准输入输出，一行一条 JSON
钱包后台（Go）        rwa serve --stdio：密钥库、签名、资料包、审计，和命令行钱包是同一份代码
```

口令从界面经外壳传给后台，只在后台的内存里用，不落盘、不写日志。闲置一段时间后台自动上锁。

不装 Rust、不起节点，只看界面（后台是假的，口令提示写在锁屏上）：

```bash
pnpm dev:wallet:mock
```

真的钱包（会先编出钱包后台，再编外壳；第一次编外壳要几分钟）：

```bash
pnpm dev:wallet
```

打成 macOS 的 `.app`，结果在 `apps/wallet/src-tauri/target/release/bundle/macos/`：

```bash
pnpm build:wallet
```

钱包的数据目录默认是 `~/.rwa`，和命令行钱包共用；想用别的目录，启动前设环境变量 `RWA_HOME`。节点地址和区块浏览器地址在钱包的“设置”里改。

## 检查

```bash
pnpm typecheck
```

```bash
pnpm test
```

```bash
pnpm build
```

钱包后台的协议由 Go 测试覆盖：`go test ./internal/walletapp/`。

对着真的节点走一遍主线（起一个 `rwad` 和 `rwascan`，用钱包后台登记、签发、转让、核销、审计，每一笔和命令行钱包对照，再核对 `rwascan` 的接口），在仓库根目录运行：

```bash
scripts/ui_e2e.sh
```

想对着这条链看浏览器页面，先打包浏览器前端，再让脚本通过后多留几分钟，然后打开 <http://127.0.0.1:28645>：

```bash
RWA_E2E_HOLD=300 scripts/ui_e2e.sh
```
