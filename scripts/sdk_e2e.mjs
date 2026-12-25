// sdk_e2e.sh 的后半段：用装好的 SDK 对着真节点走一遍，每一步都让命令行钱包 rwa 来核对。不单独执行。
// 参数是 rwad 和 rwa 所在的目录。
import { execFileSync, spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import assert from "node:assert/strict";
import { randomBytes } from "node:crypto";
import { Account, connect, decodeTx, decryptKeyfile, encryptKeyfile, NodeClient, parseAmount, signTx } from "@eondeed/sdk";

const bin = process.argv[2], port = Number(process.env.RWA_E2E_PORT ?? 28545), url = `http://127.0.0.1:${port}`;
const dir = mkdtempSync(join(tmpdir(), "eondeed-sdk-"));
const log = join(dir, "node.log");
const password = randomBytes(16).toString("hex"); // 只保护这次测试的一次性密钥
const env = { ...process.env, RWA_HOME: join(dir, "wallet"), RWA_RPC: url, RWA_PASSWORD: password };
const rwa = (...a) => execFileSync(join(bin, "rwa"), a, { env, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
const rwaJson = (...a) => JSON.parse(rwa("--json", ...a));
const started = Date.now();
const ok = (s) => console.log(`${((Date.now() - started) / 1000).toFixed(1).padStart(5)}s  通过  ${s}`);
let node, proxy;
try {
  // 账户：发行人和验证者由 Go 钱包生成，alice 和 bob 由 SDK 生成后交给 Go 钱包。
  for (const n of ["issuer", "validator"]) rwa("keys", "new", n);
  const keys = join(env.RWA_HOME, "keys");
  mkdirSync(keys, { recursive: true });
  const issuer = await decryptKeyfile(readFileSync(join(keys, "issuer.key.json"), "utf8"), password);
  const [alice, bob] = [Account.generate(), Account.generate()];
  for (const [n, a] of [["alice", alice], ["bob", bob]]) writeFileSync(join(keys, `${n}.key.json`), JSON.stringify(await encryptKeyfile(a, n, password)), { mode: 0o600 });
  for (const [n, a] of [["issuer", issuer], ["alice", alice], ["bob", bob]]) assert.equal(rwaJson("keys", "show", n).address, a.address);
  ok("密钥文件两边互通，地址一致");

  execFileSync(join(bin, "rwad"), ["init", "--home", join(dir, "node"), "--chain-id", "sdk-e2e", "--operator", rwaJson("keys", "show", "validator").address,
    "--alloc", `${issuer.address}:100rwc`, "--alloc", `${alice.address}:100rwc`, "--block-interval-ms", "500"], { stdio: "ignore" });
  node = spawn(join(bin, "rwad"), ["start", "--home", join(dir, "node"), "--rpc", `127.0.0.1:${port}`], { stdio: ["ignore", "ignore", openSync(log, "w")] });
  const gone = new Promise((_, no) => node.once("exit", (code) => no(new Error(`节点退出了，退出码 ${code}`))));
  gone.catch(() => {});
  const rpc = new NodeClient(url);
  for (let i = 0; ; i++) { try { await rpc.status(); break; } catch (e) { if (i > 100) throw e; await Promise.race([gone, new Promise((r) => setTimeout(r, 100))]); } }
  const { genesis_hash } = await rpc.params();
  const chain = connect(url, { chainId: "sdk-e2e", genesisHash: genesis_hash });
  const balance = async (a) => BigInt((await rpc.account(a.address)).balance);

  await Promise.all([chain.signRegister(issuer).then((t) => chain.send(t)), chain.signRegister(alice).then((t) => chain.send(t))]);
  ok("REGISTER：两个账户登记成功");
  const pay = await chain.signPay(alice, { to: bob.address, amount: parseAmount("20rwc") });
  const paid = await chain.send(pay);
  assert.equal(await balance(bob), 20_000_000n);
  ok(`PAY：第 ${paid.height} 块上链，收款方余额正确`);
  await chain.send(await chain.signRegister(bob));

  const document = { 仓单编号: "WR-SDK-1", 货物: [{ 品名: "电解铜", 数量: 25000, 单位: "千克" }], 估值_分: 187500000, 流水号: 18446744073709551615n };
  const files = [{ name: "质检报告.pdf", data: new TextEncoder().encode("%PDF 报告") }, { name: "照片.jpg", data: randomBytes(300_000) }];
  // Go 钱包把附件存出来，内容要和给 SDK 的一样。
  const savedByGo = (as, file) => {
    const out = mkdtempSync(join(dir, "files-"));
    rwa("doc", "verify", "--package", file, "--as", as, "--files-dir", out);
    for (const f of files) assert.deepEqual(readFileSync(join(out, f.name)), Buffer.from(f.data));
  };
  const receipts = [];
  for (const [retentionDays, tier] of [[365, "single"], [3650, "dual"]]) {
    const issued = await chain.signIssue(issuer, { holder: alice.address, retentionDays, document, files });
    const file = join(dir, `${tier}.json`);
    writeFileSync(file, JSON.stringify(issued.pkg));
    await chain.send(issued.tx);
    assert.equal((await rpc.asset(issued.assetId)).tier, tier);
    savedByGo("alice", file);
    const opened = await chain.openPackage(alice, issued.pkg);
    assert.deepEqual([opened.document["流水号"], opened.document.attachments.length], [document["流水号"], 2]);
    const forBob = await chain.grantPackage(alice, issued.pkg, bob.address);
    writeFileSync(file, JSON.stringify(forBob));
    savedByGo("bob", file);
    receipts.push({ id: issued.assetId, tier });
  }
  ok("ISSUE：单签和双签仓单各一张；Go 钱包能打开 SDK 的资料包和附件，并和链上承诺对上");

  const dual = receipts[1].id;
  const params = await rpc.params();
  const weak = signTx(alice, { chainId: "sdk-e2e", nonce: BigInt((await rpc.account(alice.address)).pending_nonce), payload: { type: "TRANSFER", assetId: dual, to: bob.address, expectedVersion: 0n } },
    { baseFee: BigInt(params.params.base_fee), registerFee: 0n });
  await assert.rejects(rpc.submit(weak.raw), (e) => e.rpcCode === -32000);
  ok("双签仓单少带一个签名，节点拒绝");
  for (const { id } of receipts) await chain.send(await chain.signTransfer(alice, { assetId: id, to: bob.address }));
  ok("TRANSFER：两张都转到 bob 名下");
  for (const { id } of receipts) await chain.send(await chain.signRedeem(bob, { assetId: id }));
  for (const { id, tier } of receipts) {
    const a = await rpc.asset(id);
    assert.deepEqual([a.holder, a.status, a.version], [bob.address, "redeemed", 2]);
    rwa("asset", "audit", id);
    assert.deepEqual(rwaJson("asset", "history", id).map?.((s) => s.sig_algs.length) ?? [], tier === "dual" ? [2, 2, 2] : [1, 1, 1]);
  }
  ok("REDEEM：两张都核销；Go 钱包逐笔验签，审计通过");

  writeFileSync(join(dir, "doc.json"), JSON.stringify({ a: "Go 签发", n: 7 }));
  writeFileSync(join(dir, "附件.bin"), files[1].data);
  const byGo = rwaJson("asset", "issue", "--from", "issuer", "--holder", "alice", "--days", "30", "--doc", join(dir, "doc.json"), "--file", join(dir, "附件.bin"), "--out", join(dir, "go.json"), "--wait");
  const fromGo = await chain.openPackage(alice, JSON.parse(readFileSync(join(dir, "go.json"), "utf8")));
  assert.deepEqual([fromGo.document.n, fromGo.asset.id, fromGo.files[0].name], [7, byGo.asset_id, "附件.bin"]);
  assert.deepEqual(Buffer.from(fromGo.files[0].data), files[1].data);
  ok("Go 钱包签发的资料包，SDK 能打开并核对，附件也对");

  const before = await balance(bob);
  for (let i = 0; i < 2; i++) assert.deepEqual(await chain.send(pay.raw), paid);
  assert.equal(await balance(bob), before);
  ok("同一笔付款再发两次：只算一次，答复是早已上链");
  const twins = [];
  const nonce = (await rpc.account(alice.address)).pending_nonce;
  for (const amount of [1n, 2n]) twins.push(await chain.signPay(alice, { to: bob.address, amount }, { nonce }));
  await chain.send(twins[0]);
  await assert.rejects(chain.send(twins[1]), (e) => e.code === "rejected" && e.canReplace);
  const poor = await chain.signPay(alice, { to: bob.address, amount: parseAmount("9999rwc") });
  await assert.rejects(chain.send(poor), (e) => e.code === "rejected" && e.canReplace);
  ok("Nonce 重复、余额不足：节点拒绝，提示可以另签");

  // 中间插一个代理：把请求交给节点，但头两次提交的答复都丢掉。
  let drops = 2;
  proxy = createServer(async (req, res) => {
    let body = "";
    for await (const c of req) body += c;
    const r = await fetch(url, { method: "POST", headers: { "Content-Type": "application/json" }, body });
    const text = await r.text();
    if (body.includes("tx_submit") && drops-- > 0) return req.socket.destroy();
    res.writeHead(r.status, { "Content-Type": "application/json" }).end(text);
  });
  await new Promise((r) => proxy.listen(0, "127.0.0.1", r));
  const flaky = connect(`http://127.0.0.1:${proxy.address().port}`);
  const start = await balance(bob);
  await flaky.send(await flaky.signPay(alice, { to: bob.address, amount: parseAmount("1.5rwc") }));
  assert.equal(await balance(bob), start + 1_500_000n);
  assert.equal(drops, -1);
  ok("两次提交的答复都丢了：自动重发，只付了一次");
  assert.equal(decodeTx((await rpc.tx(pay.txid, true)).raw).wid, pay.wid);
  console.log("全部通过");
} catch (e) {
  process.exitCode = 1;
  console.error(`       失败  ${e.stack}`);
  if (node) console.error(`节点最后的日志：\n${readFileSync(log, "utf8").split("\n").slice(-20).join("\n")}`);
} finally {
  proxy?.close();
  node?.kill();
  rmSync(dir, { recursive: true, force: true });
}
