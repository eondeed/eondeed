# EonDeed 的图形界面

这里包含区块浏览器和桌面钱包。它们共用一套类型（`packages/sdk`）和一套组件（`packages/ui`）。

```
packages/sdk      类型、浏览器接口的客户端、金额和哈希的格式化、当前语言
packages/ui       设计令牌、logo 和共用组件；brand/ 是 logo 的 SVG 原件
apps/explorer     区块浏览器（Vite + React）
apps/wallet       钱包界面（Vite + React）和 src-tauri/ 里的 Tauri 外壳
```

## 颜色和 logo

颜色都从 logo 来，定义在 `packages/ui/src/styles.css`，深浅两套：

- 墨蓝做底和正文，主按钮用中性色（深色主题下暖白，浅色主题下墨蓝）。
- 朱红只用在三处：logo、双签、当前导航项的图标。焦点框用正文色，红框会被看成出错。
- ML-DSA-44 签名是墨蓝灰，SLH-DSA 签名是朱红。单签仓单只有前一种，双签仓单两种都有。
- 错误用玫红，并且总带图标，不与朱红混淆。

logo 用 `@eondeed/ui` 的 `Mark`（只有图形）和 `Logo`（横版，中文界面带“恒契链”），不要另外画。保持等比，四周至少留图形高度的四分之一，不加阴影和描边，小尺寸只用 `Mark`。

区块浏览器在顶栏显示课程设计署名，钱包在欢迎、解锁和建户页左下角，登录后隐藏。组件为 `@eondeed/ui` 的 `CourseIdentity`，课程名与署名在 `packages/ui/src/i18n/course.ts`。校徽取自[复旦大学标识系统](https://www.fudan.edu.cn/bsxt/)，原图随前端打包在 `packages/ui/brand/fudan-emblems.png`，页面只显示左侧蓝色校徽。

钱包欢迎页和解锁页右侧的仓单动画在 `apps/wallet/src/stack.tsx`，样式在 `src/index.css` 的 `.receipt-*`。新仓单落到一叠上，签字用墨蓝灰，朱印的左右两半合拢后压下，再整叠下沉一层。系统设了减少动态效果时不动。

钱包图标改 `apps/wallet/src-tauri/icons/source.svg`，再用 `pnpm --filter @eondeed/wallet exec tauri icon src-tauri/icons/source.svg` 重新生成。它会多生成手机和 Windows 商店用的尺寸，仓库里只留 `tauri.conf.json` 列出的几个。

## 版式

钱包的版式和区块浏览器一致：不套卡片，靠 1px 的横线和整条换底色分区；标题用粗体大字；字段是名称在左、值在右，一行一条线；填色的块不描边；字号跟着窗口走。规则写在各应用的 `src/index.css` 里，改字号基准、标题字或字段行时两边一起改。

钱包里内容多的流程（签发仓单、核验资料包）占一整页，弹窗只放几步就完的操作。签之前一定要看到的警告放在摘要最前面。

钱包窗口用的是系统 WebKit（和 Safari 同一个），改完要在那里看一遍，有些差别在 Chrome 里看不出来：合并边框的表格会把半透明的线画两遍，没填的日期框会显示今天的日期。

中文标题用 Noto Sans SC 粗体，和 logo 里的“恒契链”同一款字，只裁出词典里用到的字，放在 `src/fonts/heading.woff2`。钱包的词典里有了新的字，`src/fonts/heading.test.ts` 会列出缺哪些，这时重新裁一次。需要 `pip install fonttools brotli` 和 Noto Sans SC 的可变字体：

```bash
pnpm --filter @eondeed/wallet font <字体文件.ttf>
```

## 中英文

界面文字都在词典里：两个应用各有 `src/i18n/zh.tsx` 和 `en.tsx`，共用包在 `src/text.ts`。英文的类型取自中文，漏译一条类型检查就过不去；词典以外写了中文，`apps/wallet/src/language.test.ts` 会失败。

钱包和浏览器默认英文；在界面里选过就用选的。网页把选择存在 `localStorage`，钱包存在 `settings.json`。

钱包后台和节点的说明是中文的。后台按 `internal/walletapp/messages_en.go` 的对照表给每条说明附上英文，新加说明时要在表里补一条，测试会检查。表里没有的节点内部错误，英文界面会显示中文原文。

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

然后打开 <http://127.0.0.1:8088>。按 `/` 定位到搜索框，方向键选择匹配项，回车打开详情，Esc 收起结果。

版面和官网 www.eondeed.com 一致：内容铺满屏幕宽度，段落之间换底色，用细线分隔，不套卡片。结构在 `apps/explorer/src/layout.tsx`，样式在 `src/index.css`。

中文大标题用思源黑体 Bold，只带词典里出现过的字。改了中文词典以后，如果测试提示缺字，就重新裁一次（参数是本机的思源黑体可变字体）：

```bash
pnpm --filter @eondeed/explorer font ~/Library/Fonts/NotoSansSC-VariableFont_wght.ttf
```

## 钱包

钱包分三层，密钥只在最里面一层：

```
界面（WebView）       不能联网，不能读写文件，只能调外壳的六个命令，以及拖动和放大窗口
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

在演示地址后加 `?lang=zh` 可直接进入中文解锁页，`?fresh&lang=zh` 可查看首次建户和备份流程。登录后从侧栏底部切换账户。仓单和地址簿的搜索仅筛选已加载的数据，按 Esc 清空筛选。

真的钱包（会先编出钱包后台，再编外壳；第一次编外壳要几分钟）：

```bash
pnpm dev:wallet
```

打成 macOS 的 `.app`，结果在 `apps/wallet/src-tauri/target/release/bundle/macos/`。这样打的包默认连本机的节点：

```bash
pnpm build:wallet
```

钱包的数据目录默认是 `~/.rwa`，和命令行钱包共用；想用别的目录，启动前设环境变量 `RWA_HOME`。节点地址和区块浏览器地址在钱包的“设置”里改；装过旧版、保存过设置的，换成新安装包后仍用原来的地址。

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
