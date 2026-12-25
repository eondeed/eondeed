// 把钱包后台 rwa 编出来，放到 Tauri 找随包程序的地方。
// Tauri 要求文件名带目标三元组：binaries/rwa-aarch64-apple-darwin，Windows 再加 .exe。
//
// 目标由 `tauri build --target` 决定，没指定时是本机。环境变量：
//   EONDEED_RPC_URL、EONDEED_EXPLORER_URL   编进去的默认地址，不设就指向本机
import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join } from "node:path";

const OS = { darwin: "darwin", windows: "windows", linux: "linux" };
const ARCH = { aarch64: "arm64", x86_64: "amd64" };

const hostTriple = () => /^host: (.+)$/m.exec(execFileSync("rustc", ["-vV"], { encoding: "utf8" }))?.[1];
const triple = process.env.TAURI_ENV_TARGET_TRIPLE || hostTriple();
const goos = OS[triple?.split("-")[2]];
const goarch = ARCH[triple?.split("-")[0]];
if (!goos || !goarch) {
  console.error(`不支持的目标：${triple}`);
  process.exit(1);
}

const ldflags = ["-s", "-w"];
for (const [name, env] of [["DefaultRPC", "EONDEED_RPC_URL"], ["DefaultExplorer", "EONDEED_EXPLORER_URL"]]) {
  if (process.env[env]) ldflags.push("-X", `eondeed/internal/walletapp.${name}=${process.env[env]}`);
}

const dir = join(import.meta.dirname, "../src-tauri/binaries");
const out = join(dir, `rwa-${triple}${goos === "windows" ? ".exe" : ""}`);
mkdirSync(dir, { recursive: true });
execFileSync("go", ["build", "-trimpath", "-ldflags", ldflags.join(" "), "-o", out, "./cmd/rwa"], {
  cwd: join(import.meta.dirname, "../../../.."),
  env: { ...process.env, GOOS: goos, GOARCH: goarch, CGO_ENABLED: "0" },
  stdio: "inherit",
});
console.log(`钱包后台已生成：${out}`);
