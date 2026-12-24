// 检查一个编好的钱包后台能不能用：启动它，建账户、解锁、存设置、导出，再连一次节点。
// 用的是临时目录，不碰本机的钱包。
//
//   node check-backend.mjs <rwa 的路径>
//
// 设了 EONDEED_RPC_URL、EONDEED_EXPLORER_URL 时，核对编进去的默认地址，并连一次这个节点。
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { existsSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

const home = mkdtempSync(join(tmpdir(), "rwa-check-"));
const env = { ...process.env, RWA_HOME: home };
delete env.RWA_RPC;
const child = spawn(process.argv[2], ["serve", "--stdio"], { env, stdio: ["pipe", "pipe", "inherit"] });
const exited = new Promise((resolve, reject) => child.on("error", reject).on("exit", resolve));
const timer = setTimeout(() => {
  console.error("60 秒内没有做完");
  child.kill();
  process.exit(1);
}, 60_000);

const waiting = new Map();
createInterface({ input: child.stdout }).on("line", (line) => {
  const msg = JSON.parse(line);
  if (msg.id) waiting.get(msg.id)?.(msg);
});
let id = 0;
const ask = (method, params) =>
  new Promise((resolve) => {
    waiting.set(++id, resolve);
    child.stdin.write(`${JSON.stringify({ id, method, params })}\n`);
  });
async function call(method, params) {
  const { result, error } = await ask(method, params);
  assert.equal(error, undefined, `${method}: ${error?.message}`);
  return result;
}

const { EONDEED_RPC_URL: rpc, EONDEED_EXPLORER_URL: explorer } = process.env;
const { settings } = await call("app.info");
if (rpc) assert.equal(settings.rpc_url, rpc);
if (explorer) assert.equal(settings.explorer_url, explorer);

const password = randomBytes(12).toString("hex");
const { address } = await call("keys.create", { name: "check", password });
assert.match(address, /^[0-9a-f]{96}$/);
await call("session.lock", {});
assert.equal((await ask("session.unlock", { name: "check", password: `${password}x` })).error?.code, "bad_password");
assert.equal((await call("session.unlock", { name: "check", password })).unlocked, true);
// 存两次：第二次要能覆盖已有的文件。
for (const minutes of [5, 15]) await call("settings.set", { ...settings, auto_lock_minutes: minutes });
assert.equal((await call("settings.get")).auto_lock_minutes, 15);
const dest = join(home, "backup.json");
await call("keys.export", { name: "check", dest });
assert.ok(existsSync(dest));

if (rpc) {
  const { status } = await call("chain.status");
  console.log(`连上 ${rpc}：${status.chain_id}，高度 ${status.height}`);
}

// 关掉标准输入，它应当自己退出。
child.stdin.end();
assert.equal(await exited, 0);
clearTimeout(timer);
rmSync(home, { recursive: true, force: true });
console.log("钱包后台正常");
