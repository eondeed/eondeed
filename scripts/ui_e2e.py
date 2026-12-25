#!/usr/bin/env python3
"""ui_e2e.sh 的后半段：驱动钱包后台 rwa serve --stdio 走一遍答辩主线，
每一笔都和命令行钱包 rwa --json 的输出对照，最后核对 rwascan 的接口。

不单独执行：节点、rwascan 和环境变量（RWA_HOME、RWA_RPC、RWA_PASSWORD）
由 ui_e2e.sh 准备好。只用标准库。
"""

import argparse
import json
import os
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

MLDSA, SLHDSA = "ML-DSA-44", "SLH-DSA-SHA2-128s"
SLHDSA_SIG_BYTES = 7856


class Failed(Exception):
    pass


class WalletError(Exception):
    def __init__(self, code, message, message_en=""):
        super().__init__(f"{code}: {message}")
        self.code, self.message, self.message_en = code, message, message_en


def has_han(text):
    return any("\u4e00" <= ch <= "\u9fff" for ch in text)


class Backend:
    """和图形钱包的外壳一样：往后台的标准输入一行写一条请求，从标准输出读回答和通知。"""

    def __init__(self, rwa):
        self.proc = subprocess.Popen(
            [rwa, "serve", "--stdio"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1
        )
        self.next_id = 0
        self.last_id = 0
        self.replies = {}
        self.events = []
        self.errors = []
        self.cond = threading.Condition()
        threading.Thread(target=self._read, daemon=True).start()

    def _read(self):
        for line in self.proc.stdout:
            try:
                msg = json.loads(line)
            except ValueError:
                continue
            with self.cond:
                if "id" in msg and msg["id"] is not None:
                    self.replies[msg["id"]] = msg
                elif "method" in msg:
                    self.events.append((msg["method"], msg.get("params")))
                self.cond.notify_all()
        with self.cond:
            self.replies[None] = {}
            self.cond.notify_all()

    def call(self, method, params=None, timeout=60):
        self.next_id += 1
        rid = self.last_id = self.next_id
        req = {"id": rid, "method": method}
        if params is not None:
            req["params"] = params
        self.proc.stdin.write(json.dumps(req, ensure_ascii=False) + "\n")
        self.proc.stdin.flush()
        deadline = time.time() + timeout
        with self.cond:
            while rid not in self.replies:
                if None in self.replies:
                    raise Failed(f"钱包后台在回答 {method} 之前退出了")
                left = deadline - time.time()
                if left <= 0:
                    raise Failed(f"{method} 在 {timeout} 秒内没有回答")
                self.cond.wait(left)
            msg = self.replies.pop(rid)
        err = msg.get("error")
        if err:
            e = WalletError(err.get("code", "?"), err.get("message", ""), err.get("message_en", ""))
            self.errors.append((method, e))
            raise e
        return msg.get("result")

    def fails(self, code, method, params=None):
        """这次调用必须失败，而且错误码是 code。返回错误信息。"""
        try:
            self.call(method, params)
        except WalletError as e:
            check(e.code == code, f"{method} 的错误码应为 {code}，实际是 {e.code}（{e.message}）")
            return e.message
        raise Failed(f"{method} 本应失败（{code}），却成功了")

    def wait_event(self, name, match, timeout=30):
        deadline = time.time() + timeout
        with self.cond:
            while True:
                for ev, data in self.events:
                    if ev == name and match(data or {}):
                        return data
                left = deadline - time.time()
                if left <= 0:
                    raise Failed(f"{timeout} 秒内没有等到通知 {name}")
                self.cond.wait(left)

    def events_of(self, name, match):
        with self.cond:
            return [d for ev, d in self.events if ev == name and match(d or {})]

    def close(self):
        """关掉标准输入，等后台自己退出。外壳退出时靠的就是这一点。"""
        self.proc.stdin.close()
        try:
            return self.proc.wait(3)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            raise Failed("关掉标准输入 3 秒后钱包后台还没有退出")


STEP = 0


def step(title):
    global STEP
    STEP += 1
    print(f"\n[{STEP}] {title}", flush=True)


def ok(msg):
    print(f"    通过：{msg}", flush=True)


def check(cond, msg):
    if not cond:
        raise Failed(msg)


PROBLEMS = []


def problem(msg):
    """记下一处不对的地方，但接着往下跑，最后一起算失败。用在不影响后面步骤的问题上。"""
    PROBLEMS.append(msg)
    print(f"    问题：{msg}", flush=True)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--rwa", required=True)
    ap.add_argument("--scan", required=True)
    ap.add_argument("--work", required=True)
    ap.add_argument("--first-step", type=int, default=1)
    args = ap.parse_args()
    global STEP
    STEP = args.first_step - 1
    password = os.environ["RWA_PASSWORD"]

    def cli(*argv):
        """命令行钱包的 --json 输出，用来对照。"""
        out = subprocess.run([args.rwa, "--json", *argv], capture_output=True, text=True)
        check(out.returncode == 0, f"rwa --json {' '.join(argv)} 失败：{out.stderr.strip()}")
        return json.loads(out.stdout)

    def scan(path):
        try:
            with urllib.request.urlopen(args.scan + "/api/v1" + path, timeout=10) as r:
                return json.load(r)
        except urllib.error.HTTPError as e:
            raise Failed(f"rwascan {path} 返回 {e.code}：{e.read().decode(errors='replace')[:200]}")

    b = Backend(args.rwa)

    def send(req):
        """预览、签名、提交、等确认，并把结果和命令行钱包看到的同一笔交易对照。"""
        pre = b.call("tx.preview", req)
        sent = b.call("tx.send", req)
        rid = b.last_id
        check(sent["status"] == "pending", f"刚提交的交易应为 pending，实际 {sent['status']}")
        check(sent["size"] == pre["size"] and sent["fee"] == pre["fee"], "预览和实际提交的长度或手续费不一样")
        check(sent["sig_algs"] == [s["alg"] for s in pre["sigs"]], "预览和实际提交的签名算法不一样")
        stages = [p["stage"] for p in b.events_of("tx.progress", lambda p: p.get("request_id") == rid)]
        check(stages == ["signing", "signed", "submitting"], f"进度通知应为 签名、签完、提交，实际 {stages}")
        done = b.wait_event("tx.confirmed", lambda c: c.get("txid") == sent["txid"])
        tx = cli("tx", sent["txid"])
        check(tx["status"] == "confirmed", f"命令行看到这笔交易的状态是 {tx['status']}")
        check(tx["size"] == sent["size"], f"长度不一致：后台 {sent['size']}，命令行 {tx['size']}")
        check(str(tx["fee"]) == sent["fee"], f"手续费不一致：后台 {sent['fee']}，命令行 {tx['fee']}")
        check(tx["sig_algs"] == sent["sig_algs"], f"签名算法不一致：后台 {sent['sig_algs']}，命令行 {tx['sig_algs']}")
        check(tx["height"] == done["height"], f"确认高度不一致：后台 {done['height']}，命令行 {tx['height']}")
        sent["height"] = done["height"]
        sent["preview"] = pre
        return sent

    try:
        step("钱包后台连上节点，看到命令行建的账户")
        info = b.call("app.info")
        check(os.path.realpath(info["home"]) == os.path.realpath(os.environ["RWA_HOME"]), "后台用的数据目录不对")
        chain = b.call("chain.status")
        min_days = chain["params"]["dual_sig_min_days"]
        check(min_days == 3650, f"双签阈值应为 3650 天，实际 {min_days}")
        keys = {k["name"]: k for k in b.call("keys.list")}
        for name in ("warehouse", "alice", "bob", "auditor", "validator"):
            check(name in keys, f"后台没有看到命令行建的账户 {name}")
            check(not keys[name]["unlocked"], f"{name} 一开始应当是锁着的")
        addr = {n: k["address"] for n, k in keys.items()}
        ok(f"链 {chain['status'].get('chain_id', '')} 高度 {chain['status']['height']}，命令行和后台共用一套密钥库")

        step("设置里的界面语言")
        before = b.call("settings.get")
        check(before.get("lang") == "", f"没选过语言时 lang 应为空（界面按英文显示），实际 {before.get('lang')!r}")
        check(b.call("settings.set", dict(before, lang="zh"))["lang"] == "zh", "lang 没有存成 zh")
        after = b.call("settings.get")
        check(after == dict(before, lang="zh"), "改语言时其他设置不应变化")
        check(b.call("settings.set", dict(before, lang="fr"))["lang"] == "", "不认识的语言应当存成空")
        check(b.call("settings.set", before) == before, "设置没有恢复原样")
        ok("lang 可以存 zh，不认识的值存成空，其他设置不受影响")

        step("解锁：口令不对不放行")
        b.fails("bad_password", "session.unlock", {"name": "alice", "password": password + "x"})
        b.fails("locked", "tx.send", {"kind": "register", "from": "alice"})
        for name in ("warehouse", "alice", "bob", "auditor"):
            check(b.call("session.unlock", {"name": name, "password": password})["unlocked"], f"{name} 没有解锁")
        ok("错口令报 bad_password，没解锁时签名报 locked；四个账户解锁")

        step("四个账户登记公钥")
        for name in ("warehouse", "alice", "bob", "auditor"):
            s = send({"kind": "register", "from": name})
            check(s["sig_algs"] == [MLDSA, SLHDSA], f"登记交易应带两种签名，实际 {s['sig_algs']}")
            check(b.call("account.get", {"account": name})["registered"], f"{name} 没有登记成功")
        ok(f"登记交易 {s['size']} 字节，两种签名都带；本机签名用了 {s['sign_ms']} 毫秒")

        step("后台新建一个账户，收款后登记")
        new = b.call("keys.create", {"name": "newcomer", "password": password})
        check(new["unlocked"] and len(new["address"]) == 96, "新账户应当已解锁，地址 96 位")
        check(cli("keys", "show", "newcomer")["address"] == new["address"], "命令行看到的新账户地址不一样")
        before = int(b.call("account.get", {"account": "alice"})["balance"])
        pay = send({"kind": "pay", "from": "alice", "to": new["address"], "amount": "5rwc"})
        check(pay["sig_algs"] == [MLDSA], f"转账应只带 ML-DSA-44，实际 {pay['sig_algs']}")
        got = b.call("account.get", {"account": new["address"]})
        check(got["balance"] == "5000000", f"新账户应收到 5 RWC，余额是 {got['balance']}")
        check(str(cli("account", "newcomer")["balance"]) == got["balance"], "命令行看到的余额不一样")
        after = int(b.call("account.get", {"account": "alice"})["balance"])
        check(before - after == 5_000_000 + int(pay["fee"]), "付款方少掉的应当正好是金额加手续费")
        send({"kind": "register", "from": "newcomer"})
        ok(f"转账 {pay['size']} 字节，手续费 {pay['fee']}；新账户登记成功")

        step("签发两张仓单：留证 365 天单签，3,650 天双签")
        doc = {
            "仓单编号": "WR-2026-0001",
            "仓储机构": "示例仓储（模拟）",
            "存货人": "示例贸易（模拟）",
            "货物": [{"品名": "电解铜", "规格": "Cu-CATH-1", "数量": 25000, "单位": "千克"}],
            "估值_分": 187500000,
            "入库日期": "2026-12-24",
            "存放天数": 90,
        }
        short = send({"kind": "issue", "from": "warehouse", "to": "alice", "days": 365, "doc": doc})
        long_doc = dict(doc, 仓单编号="WR-2026-0002")
        long = send({"kind": "issue", "from": "warehouse", "to": "alice", "days": min_days, "doc": long_doc})
        for s, tier, algs in ((short, "single", [MLDSA]), (long, "dual", [MLDSA, SLHDSA])):
            check(s["preview"]["tier"] == tier and s["tier"] == tier, f"档位应为 {tier}")
            check(s["sig_algs"] == algs, f"签名算法应为 {algs}，实际 {s['sig_algs']}")
            check(s["asset_id"] == s["preview"]["asset_id"], "预览给出的资产 ID 和实际签发的不一样")
            shown = cli("asset", "show", s["asset_id"])
            check(shown["issuer"] == addr["warehouse"] and shown["holder"] == addr["alice"], "链上的发行人或持有人不对")
            check(shown["tier"] == tier and shown["status"] == "active" and shown["version"] == 0, "链上的档位、状态或版本不对")
            check(os.path.isfile(s["package"]), "资料包没有存到本机")
            check("电解铜" not in open(s["package"], encoding="utf-8").read(), "资料包里出现了明文")
        extra = long["size"] - short["size"]
        check(extra >= SLHDSA_SIG_BYTES, f"双签应当多出一份 SLH-DSA 签名（{SLHDSA_SIG_BYTES} 字节），实际只多 {extra}")
        held = {a["id"] for a in b.call("asset.list", {"account": "alice"})["held"]}
        issued = {a["id"] for a in b.call("asset.list", {"account": "warehouse"})["issued"]}
        check({short["asset_id"], long["asset_id"]} <= held, "持有人名下没有列出这两张仓单")
        check({short["asset_id"], long["asset_id"]} <= issued, "发行人签发的仓单里没有列出这两张")
        ok(f"单签签发 {short['size']} 字节，双签签发 {long['size']} 字节，多出 {extra} 字节；链上只有承诺")

        step("核验资料，追加授权")
        v = b.call("doc.verify", {"asset_id": long["asset_id"], "as": "alice"})
        check(v["valid"] and v["document"] == long_doc, "持有人解密出的资料和签发时的不一样")
        check(v["commitment"] == long["commitment"], "重算的承诺和签发时的不一样")
        # 没被授权不算“核验没通过”（那是资料被改动），后台按选错了账户处理。
        denied = b.fails("invalid", "doc.verify", {"asset_id": long["asset_id"], "as": "bob"})
        g = b.call("doc.grant", {"asset_id": long["asset_id"], "as": "alice", "to": "bob"})
        check(addr["bob"] in g["recipients"], "授权之后收件人里没有 bob")
        check(b.call("doc.verify", {"asset_id": long["asset_id"], "as": "bob"})["valid"], "bob 获授权后核验没有通过")
        ok(f"持有人解密后重算的承诺与链上一致；没授权的人打不开（{denied}）；授权后可以")

        step("转让双签仓单：省略 SLH-DSA 被节点拒绝，补上后成功")
        move = {"kind": "transfer", "from": "alice", "to": "bob", "asset_id": long["asset_id"]}
        pre = b.call("tx.preview", dict(move, omit_slhdsa=True))
        check(pre.get("omits_required_sig") is True and [s["alg"] for s in pre["sigs"]] == [MLDSA], "预览应当指出少了一种必需的签名")
        why = b.fails("rejected", "tx.send", dict(move, omit_slhdsa=True))
        still = b.call("asset.get", {"id": long["asset_id"]})
        check(still["holder"] == addr["alice"] and still["version"] == 0, "被拒绝之后仓单不应有变化")
        last = b.call("activity.list", {"account": "alice", "limit": 1})[0]
        check(last["kind"] == "transfer" and last["status"] == "rejected", "活动里应当记下这笔被拒绝的转让")
        moved = send(move)
        check(moved["sig_algs"] == [MLDSA, SLHDSA], f"双签仓单的转让应带两种签名，实际 {moved['sig_algs']}")
        now = b.call("asset.get", {"id": long["asset_id"]})
        check(now["holder"] == addr["bob"] and now["version"] == 1, "转让之后持有人应为 bob，版本 1")
        check(cli("asset", "show", long["asset_id"])["holder"] == addr["bob"], "命令行看到的持有人不是 bob")
        ok(f"节点拒绝的原因：{why}；补上签名后转让成功，{moved['size']} 字节")

        step("转让并核销单签仓单")
        m2 = send({"kind": "transfer", "from": "alice", "to": "bob", "asset_id": short["asset_id"]})
        check(m2["sig_algs"] == [MLDSA], f"单签仓单的转让应只带 ML-DSA-44，实际 {m2['sig_algs']}")
        r = send({"kind": "redeem", "from": "bob", "asset_id": short["asset_id"]})
        gone = b.call("asset.get", {"id": short["asset_id"]})
        check(gone["status"] == "redeemed" and gone["version"] == 2, f"核销之后应为已核销、版本 2，实际 {gone['status']}、{gone['version']}")
        check(cli("asset", "show", short["asset_id"])["status"] == "redeemed", "命令行看到的状态不是已核销")
        # 后台在签名之前就看到仓单已核销，不会把交易发给节点，所以是 invalid 而不是 rejected。
        b.fails("invalid", "tx.send", {"kind": "transfer", "from": "bob", "to": "alice", "asset_id": short["asset_id"]})
        ok(f"单签转让 {m2['size']} 字节，核销 {r['size']} 字节；已核销的仓单不能再转让")

        step("流转历史、审计和状态证明")
        hist = b.call("asset.history", {"id": long["asset_id"]})
        check([h["type"] for h in hist] == ["ISSUE", "TRANSFER"], f"历史应为 签发、转让，实际 {[h['type'] for h in hist]}")
        check(hist[0]["to"] == addr["alice"] and hist[1]["to"] == addr["bob"], "历史里每一步的接收人不对")
        check(hist[0]["txid"] == long["txid"] and hist[1]["txid"] == moved["txid"], "历史里的交易 ID 和实际提交的不一样")
        check(all(h["time_ms"] > 0 for h in hist) and hist[0]["height"] < hist[1]["height"], "历史里的时间或高度不对")
        bundle_file = os.path.join(args.work, "long.audit.json")
        audit = b.call("asset.audit", {"asset_id": long["asset_id"], "out": bundle_file})
        check(audit["valid"] and len(audit["steps"]) == 2, "审计应当通过，共两步")
        check(audit["sig_bytes"] >= 2 * SLHDSA_SIG_BYTES, "两步都是双签，签名总长度不该这么小")
        check(audit["steps"][-1]["holder_after"] == addr["bob"], "审计得出的最终持有人不是 bob")
        wrong = audit["state_root"][:-1] + ("1" if audit["state_root"][-1] == "0" else "0")
        # 证据包存成文件之后再核验：不给状态根时逐个区块头和节点比对，给了就和它比对。
        check(os.path.isfile(bundle_file), "证据包没有写到文件")
        again = b.call("asset.audit", {"file": bundle_file})
        check(again["valid"] and again["state_root"] == audit["state_root"], "从文件核验证据包的结果和刚才不一样")
        check(b.call("asset.audit", {"file": bundle_file, "root": audit["state_root"]})["valid"], "给了正确的状态根，证据包却没通过")
        b.fails("check_failed", "asset.audit", {"file": bundle_file, "root": wrong})
        # 按仓单 ID 审计时给了状态根也必须比对，不能因为证据刚从节点取来就略过。
        # 不给高度时比的是链头的状态根，所以对的状态根要连同它的高度一起给。
        at = audit["asset"]["height"]
        same = b.call("asset.audit", {"asset_id": long["asset_id"], "height": at, "root": audit["state_root"]})
        check(same["valid"] and same["state_root"] == audit["state_root"], "按仓单 ID 审计，给了对的状态根和高度却没通过")
        b.fails("check_failed", "asset.audit", {"asset_id": long["asset_id"], "height": at, "root": wrong})
        b.fails("check_failed", "asset.audit", {"asset_id": long["asset_id"], "root": wrong})
        b.fails("invalid", "asset.audit", {"asset_id": long["asset_id"], "root": "zz"})
        proof_file = os.path.join(args.work, "long.proof.json")
        p = b.call("proof.get", {"asset_id": long["asset_id"], "out": proof_file})
        check(p["valid"] and p["exists"] and os.path.isfile(proof_file), "没有取到仓单的状态证明")
        pv = b.call("proof.verify", {"file": proof_file})
        check(pv["valid"] and pv["asset"]["holder"] == addr["bob"], "证明文件校验没有通过，或者里面的持有人不对")
        pa = b.call("proof.get", {"account": "alice"})
        check(pa["valid"] and pa["account"]["address"] == addr["alice"], "没有取到账户的状态证明")
        ok(f"审计重验了 {audit['tx_bytes']} 字节的交易，其中签名 {audit['sig_bytes']} 字节；错的状态根通不过；证明 {p['proof_bytes']} 字节")

        step("rwascan 的接口和链上一致")
        head = b.call("chain.status")["status"]["height"]
        for _ in range(100):
            summary = scan("/summary")
            if summary["indexed"] >= head:
                break
            time.sleep(0.1)
        check(summary["indexed"] >= head, f"rwascan 只索引到 {summary['indexed']}，链头是 {head}")
        check(summary["chain_id"] == "rwa-lab-1", f"链 ID 不对：{summary['chain_id']}")
        t = scan("/txs/" + moved["txid"])
        check(t["size"] == moved["size"] and t["fee"] == moved["fee"], "rwascan 里这笔转让的长度或手续费不一样")
        check(t["sig_algs"] == moved["sig_algs"] and t["height"] == moved["height"], "rwascan 里这笔转让的签名算法或高度不一样")
        a = scan("/assets/" + long["asset_id"])
        check(a["holder"] == addr["bob"] and a["tier"] == "dual" and a["status"] == "active" and a["version"] == 1, "rwascan 里双签仓单的记录不对")
        check([s["type"] for s in a["steps"]] == ["ISSUE", "TRANSFER"], "rwascan 里双签仓单的流转步骤不对")
        check(scan("/assets/" + short["asset_id"])["status"] == "redeemed", "rwascan 里单签仓单应为已核销")
        acct = scan("/accounts/" + addr["alice"])
        mine = b.call("account.get", {"account": "alice"})
        check(acct["balance"] == mine["balance"] and acct["registered"] and acct["nonce"] == mine["nonce"], "rwascan 里 alice 的余额、登记状态或 Nonce 不对")
        for q, kind in ((long["asset_id"], "asset"), (moved["txid"], "tx"), (addr["bob"], "address"), ("1", "block")):
            got_kind = scan("/search?q=" + q)["kind"]
            check(got_kind == kind, f"搜索 {q[:12]} 应当认出是 {kind}，实际 {got_kind}")
        ok(f"索引到高度 {summary['indexed']}；交易、仓单、地址、搜索都对得上")

        step("上锁和退出")
        locked = b.call("session.lock", {})
        check(set(locked["names"]) >= {"warehouse", "alice", "bob", "auditor", "newcomer"}, f"上锁的账户不全：{locked['names']}")
        b.fails("locked", "tx.send", {"kind": "pay", "from": "alice", "to": "bob", "amount": "1rwc"})
        code = b.close()
        check(code == 0, f"钱包后台的退出码应为 0，实际 {code}")
        ok("上锁后不能再签名；关掉标准输入，后台自己退出")

        step("错误说明的英文")
        check(b.errors, "这一遍里没有出现过错误，前面的拒绝演示没有跑到")
        missing = [(m, e) for m, e in b.errors if not e.message_en or has_han(e.message_en)]
        for method, e in b.errors:
            print(f"    {method} [{e.code}] {e.message}\n      -> {e.message_en}", flush=True)
        if missing:
            problem(f"{len(missing)} 条错误没有完整的英文说明，英文界面上会露出中文：\n" + "\n".join(
                f"      {m} [{e.code}] {e.message} -> {e.message_en!r}" for m, e in missing))
        else:
            ok(f"{len(b.errors)} 条错误都带英文说明")
    except (Failed, WalletError, KeyError, IndexError, TypeError) as e:
        print(f"    失败：{type(e).__name__} {e}", file=sys.stderr, flush=True)
        if b.proc.poll() is None:
            b.proc.kill()
        return 1
    if PROBLEMS:
        print(f"\n各步都跑到了，但有 {len(PROBLEMS)} 处问题：", file=sys.stderr, flush=True)
        for i, msg in enumerate(PROBLEMS, 1):
            print(f"  {i}. {msg}", file=sys.stderr, flush=True)
        return 3
    return 0


if __name__ == "__main__":
    sys.exit(main())
