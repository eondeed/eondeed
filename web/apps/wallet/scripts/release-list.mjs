// 给一个目录里的三个安装包写清单 wallet.json。
//
//   node release-list.mjs <目录>
import { createHash } from "node:crypto";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const PLATFORMS = ["macos-arm64", "macos-x64", "windows-x64"];
const NAME = /^EonDeed-Wallet-(\d+\.\d+\.\d+)-([a-z]+-[a-z0-9]+)\.(?:dmg|exe)$/;

const dir = process.argv[2];
const found = readdirSync(dir).flatMap((name) => {
  const m = NAME.exec(name);
  if (!m) return [];
  const data = readFileSync(join(dir, name));
  return [{ version: m[1], platform: m[2], name, size: data.length, sha256: createHash("sha256").update(data).digest("hex") }];
});
const files = PLATFORMS.map((p) => found.filter((f) => f.platform === p));
const versions = new Set(found.map((f) => f.version));
if (files.some((f) => f.length !== 1) || versions.size !== 1) {
  console.error(`${dir} 里应当正好有同一版本的三个安装包，现在是：${found.map((f) => f.name).join("、") || "没有"}`);
  process.exit(1);
}
const list = { version: [...versions][0], files: files.flat().map(({ version: _, ...f }) => f) };
writeFileSync(join(dir, "wallet.json"), `${JSON.stringify(list, null, 2)}\n`);
console.log(list);
