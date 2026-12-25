// 从 Noto Sans SC 可变字体裁出粗体标题用到的字，写到 src/fonts/heading.woff2，和官网、浏览器的标题、logo 里“恒契链”同一款字。
// 用到的字列在 heading-chars.txt，测试拿它检查有没有缺字。
//
//   pnpm --filter @eondeed/wallet font <NotoSansSC 可变字体的 ttf>
//
// 需要 fonttools 和 brotli（pip install fonttools brotli）。
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { headingChars } from "../src/fonts/heading-chars.ts";

const source = process.argv[2];
if (!source) {
  console.error("用法：pnpm --filter @eondeed/wallet font <字体文件>");
  process.exit(1);
}
const out = join(import.meta.dirname, "../src/fonts");
const tmp = mkdtempSync(join(tmpdir(), "heading-font-"));
try {
  const chars = headingChars();
  // 先裁字再定粗细：整套字有几万个，反过来要慢很多。
  execFileSync("pyftsubset", [source, `--text=${chars}`, "--layout-features=*", `--output-file=${join(tmp, "subset.ttf")}`]);
  execFileSync("fonttools", ["varLib.instancer", join(tmp, "subset.ttf"), "wght=700", "-o", join(tmp, "bold.ttf")], { stdio: "ignore" });
  execFileSync("fonttools", ["ttLib.woff2", "compress", "-o", join(out, "heading.woff2"), join(tmp, "bold.ttf")], { stdio: "ignore" });
  writeFileSync(join(out, "heading-chars.txt"), `${chars}\n`);
  console.log(`裁出 ${[...chars].length} 个字，${statSync(join(out, "heading.woff2")).size} 字节`);
} finally {
  rmSync(tmp, { recursive: true });
}
