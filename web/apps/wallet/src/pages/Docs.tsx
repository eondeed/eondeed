// 资料与审计：核验资料包、追加授权、审计仓单、校验证明文件。
// 这四件事都是“不靠节点的说法，自己验一遍”。
import { formatBytes, formatInt, formatTime, isHash, TX_TYPE_LABEL, type TxType } from "@eondeed/sdk";
import { HashText, Panel, SigAlgList, TierBadge } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleCheckBig, FileSearch, FolderOpen, ScrollText, ShieldCheck, UserPlus } from "lucide-react";
import { useState, type ComponentType, type ReactNode } from "react";
import { errorText, FormField, Modal, Notice, RecipientInput, Who } from "../kit";
import { useOverlay, type ModalState } from "../overlay";
import { useActive, useWallet } from "../store";
import type { AuditResult, DocGrantResult, DocVerifyResult, ProofInfo, WalletAsset } from "../types";

const TOOLS: { kind: "verify" | "grant" | "audit" | "proof-check"; icon: ComponentType<{ size?: number }>; title: string; text: string; action: string }[] = [
  { kind: "verify", icon: FileSearch, title: "核验资料包", text: "用你的私钥解开资料包，重算哈希，和链上的承诺比对。对得上，说明资料从签发到现在没有被改过。", action: "核验" },
  { kind: "grant", icon: UserPlus, title: "追加授权", text: "让另一个账户也能解开资料包。仓单转让之后，受让人要看资料，就需要这一步。", action: "授权" },
  { kind: "audit", icon: ShieldCheck, title: "审计仓单", text: "取回一张仓单的全部交易，逐笔验签名、验它确实在区块里，再把最终状态和状态根对上。", action: "审计" },
  { kind: "proof-check", icon: ScrollText, title: "校验证明文件", text: "别人发来一份状态证明，检查它是否成立：某个账户或仓单在某个高度确实是文件里说的样子。", action: "校验" },
];

export function DocsPage() {
  const { openModal } = useOverlay();
  return (
    <div className="grid max-w-4xl gap-5">
      <p className="max-w-2xl text-fg-2">仓单的资料不上链，链上只有它的哈希承诺。下面这些操作都在本机完成：钱包自己重算、自己验证，不直接相信节点返回的结论。</p>
      <Panel flush>
        <ul className="divide-y divide-line">
          {TOOLS.map((tool) => (
            <li key={tool.kind} className="flex items-center gap-4 px-5 py-4">
              <span className="grid size-10 shrink-0 place-items-center rounded-control border border-line bg-sunken text-fg-2">
                <tool.icon size={18} />
              </span>
              <div className="min-w-0 flex-1">
                <p className="font-medium">{tool.title}</p>
                <p className="mt-0.5 text-sm text-fg-2">{tool.text}</p>
              </div>
              <button type="button" className="btn shrink-0" onClick={() => openModal({ kind: tool.kind } as ModalState)}>
                {tool.action}
              </button>
            </li>
          ))}
        </ul>
      </Panel>
    </div>
  );
}

// ---------------------------------------------------------------------------

/** 当前账户有资料包的仓单。 */
function usePackaged(): WalletAsset[] {
  const me = useActive();
  const { t } = useWallet();
  const q = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  return [...(q.data?.held ?? []), ...(q.data?.issued ?? [])].filter((a) => a.package);
}

/** 选资料来源：本机已有资料包的仓单，或者别人发来的资料包文件。 */
function PackagePicker({
  assetId,
  file,
  onAsset,
  onFile,
}: {
  assetId: string;
  file: string;
  onAsset: (id: string) => void;
  onFile: (path: string) => void;
}) {
  const { t } = useWallet();
  const list = usePackaged();
  return (
    <div className="grid gap-2">
      <span className="text-sm text-fg-2">哪一份资料包</span>
      {list.length > 0 && (
        <ul className="max-h-44 divide-y divide-line overflow-y-auto rounded-control border border-line">
          {list.map((a) => (
            <li key={a.id}>
              <button
                type="button"
                aria-pressed={a.id === assetId && !file}
                onClick={() => (onFile(""), onAsset(a.id))}
                className={`flex w-full items-center gap-3 px-3 py-2 text-left text-sm hover:bg-line/60 ${a.id === assetId && !file ? "bg-line/60" : ""}`}
              >
                <TierBadge tier={a.tier} />
                <span className="num">存证 {formatInt(a.retention_days)} 天</span>
                <span className="ml-auto font-mono text-[0.8rem] text-fg-3">
                  {a.id.slice(0, 10)}…{a.id.slice(-6)}
                </span>
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <button
          type="button"
          className="btn btn-sm"
          onClick={() =>
            void t.pickOpenPath("选择资料包文件").then((p) => {
              if (p) {
                onFile(p);
                onAsset("");
              }
            })
          }
        >
          <FolderOpen size={14} />
          选资料包文件
        </button>
        {file && <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span>}
      </div>
    </div>
  );
}

function Verdict({ ok, title, children }: { ok: boolean; title: string; children?: ReactNode }) {
  return (
    <div className="flex items-start gap-3">
      <CircleCheckBig aria-hidden size={26} className={ok ? "mt-0.5 shrink-0 text-ok" : "mt-0.5 shrink-0 text-bad"} />
      <div className="min-w-0">
        <p className="text-lg font-medium">{title}</p>
        {children && <div className="mt-0.5 text-sm text-fg-2">{children}</div>}
      </div>
    </div>
  );
}

function Rows({ children }: { children: ReactNode }) {
  return <dl className="grid gap-2.5 rounded-control border border-line bg-sunken p-4 text-sm">{children}</dl>;
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[6rem_1fr] items-baseline gap-3">
      <dt className="text-fg-2">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

/** 一个“填参数、跑一次、看结果”的弹窗的公共部分。 */
function useRun<T>() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<T | null>(null);
  async function run(fn: () => Promise<T>) {
    setBusy(true);
    setError("");
    try {
      setResult(await fn());
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  }
  return { busy, error, result, run, reset: () => (setResult(null), setError("")) };
}

function RootField({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return (
    <FormField
      label="可信的状态根（可不填）"
      error={value && !isHash(value) ? "状态根是 96 位十六进制" : undefined}
      hint="填了，就只认这个状态根，完全不问节点。不填，就向当前连接的节点要区块头来比对。"
    >
      <input value={value} onChange={(e) => onChange(e.target.value.trim().toLowerCase())} spellCheck={false} aria-invalid={!!value && !isHash(value)} placeholder="从你信得过的渠道拿到的状态根" className="input font-mono text-[0.82rem]" />
    </FormField>
  );
}

// ---------------------------------------------------------------------------

export function VerifyDocModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const me = useActive();
  const { t, toast } = useWallet();
  const [assetId, setAssetId] = useState(initial);
  const [file, setFile] = useState("");
  const { busy, error, result, run, reset } = useRun<DocVerifyResult>();
  const args = { asset_id: assetId || undefined, package: file || undefined, as: me.name };

  async function exportDoc() {
    const out = await t.pickSavePath(`仓单资料-${(result?.asset.id ?? "").slice(0, 8)}.json`);
    if (!out) return;
    try {
      const r = await t.call("doc.verify", { ...args, out });
      toast("ok", `资料明文已保存到 ${r.out ?? out}。它没有加密，注意保管。`);
    } catch (e) {
      toast("bad", errorText(e));
    }
  }

  const doc = result?.document;
  const entries = doc && typeof doc === "object" && !Array.isArray(doc) ? Object.entries(doc as Record<string, unknown>) : null;

  return (
    <Modal
      title="核验资料包"
      onClose={onClose}
      wide={!!result}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              再验一份
            </button>
            <button type="button" className="btn" onClick={() => void exportDoc()}>
              导出明文
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              完成
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="btn btn-primary" disabled={(!assetId && !file) || busy} onClick={() => void run(() => t.call("doc.verify", args))}>
              {busy ? "正在核验" : "核验"}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title="资料和链上的承诺一致">
            用账户 {me.name} 的私钥解开了资料包，重算出的承诺与仓单在链上的记录相同。
          </Verdict>
          <Rows>
            <Row label="仓单">
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Row>
            <Row label="承诺">
              <HashText value={result.commitment} head={12} tail={8} />
            </Row>
            <Row label="依据">
              <span className="selectable">{result.anchor}</span>
            </Row>
          </Rows>
          <div>
            <p className="mb-2 text-sm text-fg-2">资料内容</p>
            {entries ? (
              <dl className="selectable divide-y divide-line rounded-control border border-line">
                {entries.map(([k, v]) => (
                  <div key={k} className="grid grid-cols-[8rem_1fr] gap-3 px-4 py-2">
                    <dt className="text-fg-2">{k}</dt>
                    <dd className="min-w-0 break-words">{typeof v === "string" ? v : JSON.stringify(v)}</dd>
                  </div>
                ))}
              </dl>
            ) : (
              <pre className="selectable max-h-64 overflow-auto rounded-control border border-line bg-sunken p-3 font-mono text-[0.8rem]">{JSON.stringify(doc, null, 2)}</pre>
            )}
          </div>
        </div>
      ) : (
        <div className="grid gap-4">
          <PackagePicker assetId={assetId} file={file} onAsset={setAssetId} onFile={setFile} />
          <p className="text-sm text-fg-2">
            用当前账户 <span className="text-fg">{me.name}</span> 的私钥解密。这个账户必须在资料包的授权名单里。
          </p>
          {error && <Notice tone="bad">{error}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function GrantModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const me = useActive();
  const { t } = useWallet();
  const qc = useQueryClient();
  const [assetId, setAssetId] = useState(initial);
  const [file, setFile] = useState("");
  const [to, setTo] = useState("");
  const { busy, error, result, run } = useRun<DocGrantResult>();

  const grant = () =>
    run(async () => {
      const r = await t.call("doc.grant", { asset_id: assetId || undefined, package: file || undefined, as: me.name, to });
      void qc.invalidateQueries({ queryKey: ["asset"] });
      void qc.invalidateQueries({ queryKey: ["assets"] });
      return r;
    });

  return (
    <Modal
      title="追加授权"
      onClose={onClose}
      footer={
        result ? (
          <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
            完成
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="btn btn-primary" disabled={(!assetId && !file) || !isHash(to) || busy} onClick={() => void grant()}>
              {busy ? "正在授权" : "授权"}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok title="已授权">
            <Who address={result.granted_to} /> 现在也能解开这份资料包了。授权名单里一共 {result.recipients.length} 个账户。
          </Verdict>
          <Notice tone="warn">
            授权只改了这台电脑上的资料包文件。把下面这个文件发给对方，对方才看得到资料：
            <span className="selectable mt-1 block font-mono text-[0.8rem] break-all">{result.package}</span>
          </Notice>
        </div>
      ) : (
        <div className="grid gap-4">
          <PackagePicker assetId={assetId} file={file} onAsset={setAssetId} onFile={setFile} />
          <RecipientInput label="授权给谁" value={to} onChange={setTo} exclude={me.address} />
          <p className="text-sm text-fg-3">对方必须已经登记公钥。授权不上链，不用付手续费。</p>
          {error && <Notice tone="bad">{error}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function AuditModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const { t } = useWallet();
  const [assetId, setAssetId] = useState(initial);
  const [file, setFile] = useState("");
  const [root, setRoot] = useState("");
  const [out, setOut] = useState("");
  const { busy, error, result, run, reset } = useRun<AuditResult>();
  const ready = (file || isHash(assetId)) && (!root || isHash(root));

  return (
    <Modal
      title="审计仓单"
      onClose={onClose}
      wide={!!result}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              再审一张
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              完成
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              取消
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={!ready || busy}
              onClick={() => void run(() => t.call("asset.audit", { asset_id: file ? undefined : assetId, file: file || undefined, root: root || undefined, out: out || undefined }))}
            >
              {busy ? "正在逐笔验证" : "开始审计"}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title="审计通过">
            {result.steps.length} 笔交易的签名和包含证明都成立，最终状态和状态根对得上。
          </Verdict>
          <ol className="divide-y divide-line rounded-control border border-line">
            {result.steps.map((s) => (
              <li key={s.txid} className="grid gap-x-4 gap-y-1 px-4 py-2.5 text-sm sm:grid-cols-[4.5rem_1fr_auto] sm:items-center">
                <span className="font-medium">{TX_TYPE_LABEL[s.type as TxType] ?? s.type}</span>
                <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                  <Who address={s.sender} />
                  <SigAlgList algs={s.sig_algs} showBytes={false} />
                </span>
                <span className="num text-fg-3" title={formatTime(s.time_ms)}>
                  高度 {formatInt(s.height)}，{formatBytes(s.size)}
                </span>
              </li>
            ))}
          </ol>
          <Rows>
            <Row label="仓单">
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Row>
            <Row label="证据大小">
              <span className="num">
                交易共 {formatBytes(result.tx_bytes)}，其中签名 {formatBytes(result.sig_bytes)}
              </span>
              <span className="ml-2 text-fg-3">用到 {result.headers} 个区块头</span>
            </Row>
            <Row label="状态根">
              <HashText value={result.state_root} head={12} tail={8} />
            </Row>
            <Row label="依据">
              <span className="selectable">{result.anchor}</span>
            </Row>
            {result.out && (
              <Row label="证据包">
                <span className="selectable font-mono text-[0.8rem] break-all">{result.out}</span>
              </Row>
            )}
          </Rows>
        </div>
      ) : (
        <div className="grid gap-4">
          <FormField label="仓单的资产 ID" error={!file && assetId && !isHash(assetId) ? "资产 ID 是 96 位十六进制" : undefined}>
            <textarea
              value={file ? "" : assetId}
              onChange={(e) => (setFile(""), setAssetId(e.target.value.replace(/\s+/g, "").toLowerCase()))}
              disabled={!!file}
              rows={2}
              spellCheck={false}
              placeholder={file ? "用下面选的证据包" : "96 位十六进制"}
              className="input resize-none font-mono text-[0.84rem] break-all disabled:opacity-50"
            />
          </FormField>
          <div className="flex flex-wrap items-center gap-3 text-sm">
            <button type="button" className="btn btn-sm" onClick={() => void t.pickOpenPath("选择证据包文件").then((p) => p && setFile(p))}>
              <FolderOpen size={14} />
              或者审一份证据包文件
            </button>
            {file && (
              <>
                <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span>
                <button type="button" className="link text-fg-2" onClick={() => setFile("")}>
                  不用文件
                </button>
              </>
            )}
          </div>
          <RootField value={root} onChange={setRoot} />
          {!file && (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <button type="button" className="btn btn-sm" onClick={() => void t.pickSavePath(`仓单证据-${assetId.slice(0, 8) || "导出"}.json`).then((p) => p && setOut(p))}>
                同时把证据包存成文件
              </button>
              {out && <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{out}</span>}
            </div>
          )}
          {error && <Notice tone="bad">{error}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function ProofCheckModal({ onClose }: { onClose: () => void }) {
  const { t } = useWallet();
  const [file, setFile] = useState("");
  const [root, setRoot] = useState("");
  const { busy, error, result, run, reset } = useRun<ProofInfo>();
  return (
    <Modal
      title="校验证明文件"
      onClose={onClose}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              再验一份
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              完成
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              取消
            </button>
            <button type="button" className="btn btn-primary" disabled={!file || (!!root && !isHash(root)) || busy} onClick={() => void run(() => t.call("proof.verify", { file, root: root || undefined }))}>
              {busy ? "正在校验" : "校验"}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title="证明成立">
            {result.asset_id ? "这张仓单" : "这个账户"}在高度 {formatInt(result.height)} {result.exists ? "确实存在，内容如下。" : "确实不存在。"}
          </Verdict>
          <Rows>
            {result.asset && (
              <>
                <Row label="仓单">
                  <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                    <HashText value={result.asset.id} head={12} tail={8} />
                    <TierBadge tier={result.asset.tier} />
                  </span>
                </Row>
                <Row label="持有人">
                  <Who address={result.asset.holder} />
                </Row>
                <Row label="状态">{result.asset.status === "active" ? "有效" : "已核销"}，版本 {result.asset.version}</Row>
              </>
            )}
            {result.account && (
              <>
                <Row label="账户">
                  <Who address={result.account.address} />
                </Row>
                <Row label="余额">
                  <span className="num">{result.account.balance}</span> 最小单位
                </Row>
              </>
            )}
            <Row label="状态根">
              <HashText value={result.state_root} head={12} tail={8} />
            </Row>
            <Row label="证明大小">
              <span className="num">{formatBytes(result.proof_bytes)}</span>
            </Row>
            {result.anchor && (
              <Row label="依据">
                <span className="selectable">{result.anchor}</span>
              </Row>
            )}
          </Rows>
        </div>
      ) : (
        <div className="grid gap-4">
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn" onClick={() => void t.pickOpenPath("选择证明文件").then((p) => p && setFile(p))}>
              <FolderOpen size={15} />
              选证明文件
            </button>
            {file ? <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span> : <span className="text-sm text-fg-3">仓单详情里“导出证明”得到的那种文件。</span>}
          </div>
          <RootField value={root} onChange={setRoot} />
          {error && <Notice tone="bad">{error}</Notice>}
        </div>
      )}
    </Modal>
  );
}
