// 资料与审计：核验资料包、追加授权、审计仓单、校验证明文件。
// 这四件事都是“不靠节点的说法，自己验一遍”。
import { formatBytes, formatTime, isHash, statusLabel, txTypeLabel } from "@eondeed/sdk";
import { HashText, SigAlgList, TierBadge } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleCheckBig, CircleX, FileSearch, FolderOpen, ScrollText, ShieldCheck, UserPlus } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useM } from "../i18n";
import { errorText, FormField, Modal, Money, Notice, PageHead, pickText, RecipientInput, Who } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";
import type { AuditResult, DocGrantResult, DocVerifyResult, ProofInfo, WalletAsset } from "../types";

const TOOLS = [
  { key: "verify", modal: { kind: "verify" }, icon: FileSearch },
  { key: "grant", modal: { kind: "grant" }, icon: UserPlus },
  { key: "audit", modal: { kind: "audit" }, icon: ShieldCheck },
  { key: "proof", modal: { kind: "proof-check" }, icon: ScrollText },
] as const;

export function DocsPage() {
  const m = useM();
  const { openModal } = useOverlay();
  return (
    <>
      <PageHead title={m.docs.title} sub={m.docs.intro} />
      <ul className="grid gap-3 md:grid-cols-2">
        {TOOLS.map((x) => (
          <li key={x.key}>
            <button type="button" onClick={() => openModal(x.modal)} className="card flex h-full w-full items-start gap-4 p-5 text-left transition-colors hover:bg-raised">
              <span className="grid size-10 shrink-0 place-items-center rounded-full bg-line text-fg-2">
                <x.icon size={18} />
              </span>
              <span className="min-w-0">
                <span className="block font-medium">{m.docs.tools[x.key].title}</span>
                <span className="mt-0.5 block text-sm text-fg-2">{m.docs.tools[x.key].text}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
    </>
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
  const m = useM();
  const { t } = useWallet();
  const list = usePackaged();
  return (
    <div className="grid gap-2">
      <span className="text-sm text-fg-2">{m.docs.whichPackage}</span>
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
                <span className="num">{m.docs.retention(a.retention_days)}</span>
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
            void t.pickOpenPath(m.docs.pickPackageTitle).then((p) => {
              if (p) {
                onFile(p);
                onAsset("");
              }
            })
          }
        >
          <FolderOpen size={14} />
          {m.docs.pickPackage}
        </button>
        {file && <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span>}
      </div>
    </div>
  );
}

function Verdict({ ok, title, children }: { ok: boolean; title: string; children?: ReactNode }) {
  return (
    <div className="flex items-start gap-3">
      {ok ? (
        <CircleCheckBig aria-hidden size={26} className="mt-0.5 shrink-0 text-ok" />
      ) : (
        <CircleX aria-hidden size={26} className="mt-0.5 shrink-0 text-bad" />
      )}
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
    <div className="grid grid-cols-[7rem_1fr] items-baseline gap-3">
      <dt className="text-fg-2">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

/** 一个“填参数、跑一次、看结果”的弹窗的公共部分。 */
function useRun<T>() {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [result, setResult] = useState<T | null>(null);
  async function run(fn: () => Promise<T>) {
    setBusy(true);
    setError(null);
    try {
      setResult(await fn());
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  }
  return { busy, error, result, run, reset: () => (setResult(null), setError(null)) };
}

function RootField({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const m = useM();
  return (
    <FormField
      label={m.docs.root}
      error={value && !isHash(value) ? m.docs.rootInvalid : undefined}
    >
      <input value={value} onChange={(e) => onChange(e.target.value.trim().toLowerCase())} spellCheck={false} aria-invalid={!!value && !isHash(value)} placeholder={m.docs.rootPlaceholder} className="input font-mono text-[0.82rem]" />
    </FormField>
  );
}

// ---------------------------------------------------------------------------

export function VerifyDocModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { t, toast } = useWallet();
  const [assetId, setAssetId] = useState(initial);
  const [file, setFile] = useState("");
  const { busy, error, result, run, reset } = useRun<DocVerifyResult>();
  const args = { asset_id: assetId || undefined, package: file || undefined, as: me.name };

  async function exportDoc() {
    const out = await t.pickSavePath(m.docs.verify.exportFile((result?.asset.id ?? "").slice(0, 8)));
    if (!out) return;
    try {
      const r = await t.call("doc.verify", { ...args, out });
      toast("ok", m.docs.verify.exported(r.out ?? out));
    } catch (e) {
      toast("bad", errorText(e));
    }
  }

  const doc = result?.document;
  const entries = doc && typeof doc === "object" && !Array.isArray(doc) ? Object.entries(doc as Record<string, unknown>) : null;

  return (
    <Modal
      title={m.docs.tools.verify.title}
      onClose={onClose}
      wide={!!result}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              {m.docs.verify.again}
            </button>
            <button type="button" className="btn" onClick={() => void exportDoc()}>
              {m.docs.verify.export}
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              {m.common.done}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {m.common.cancel}
            </button>
            <button type="button" className="btn btn-primary" disabled={(!assetId && !file) || busy} onClick={() => void run(() => t.call("doc.verify", args))}>
              {busy ? m.docs.verify.busy : m.docs.tools.verify.action}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title={m.docs.verify.ok} />
          <Rows>
            <Row label={m.docs.asset}>
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Row>
            <Row label={m.docs.commitment}>
              <HashText value={result.commitment} head={12} tail={8} />
            </Row>
            <Row label={m.docs.basis}>
              <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
            </Row>
          </Rows>
          <div>
            <p className="mb-2 text-sm text-fg-2">{m.docs.verify.content}</p>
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
          <p className="text-sm text-fg-2">{m.docs.verify.as(<span className="text-fg">{me.name}</span>)}</p>
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function GrantModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const m = useM();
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
      title={m.docs.tools.grant.title}
      onClose={onClose}
      footer={
        result ? (
          <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
            {m.common.done}
          </button>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {m.common.cancel}
            </button>
            <button type="button" className="btn btn-primary" disabled={(!assetId && !file) || !isHash(to) || busy} onClick={() => void grant()}>
              {busy ? m.docs.grant.busy : m.docs.tools.grant.action}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok title={m.docs.grant.ok}>
            {m.docs.grant.okText(<Who address={result.granted_to} />, result.recipients.length)}
          </Verdict>
          <Notice tone="warn">
            {m.docs.grant.sendFile}
            <span className="selectable mt-1 block font-mono text-[0.8rem] break-all">{result.package}</span>
          </Notice>
        </div>
      ) : (
        <div className="grid gap-4">
          <PackagePicker assetId={assetId} file={file} onAsset={setAssetId} onFile={setFile} />
          <RecipientInput label={m.docs.grant.to} value={to} onChange={setTo} exclude={me.address} />
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function AuditModal({ assetId: initial = "", onClose }: { assetId?: string; onClose: () => void }) {
  const m = useM();
  const { t } = useWallet();
  const [assetId, setAssetId] = useState(initial);
  const [file, setFile] = useState("");
  const [root, setRoot] = useState("");
  const [out, setOut] = useState("");
  const { busy, error, result, run, reset } = useRun<AuditResult>();
  // 状态根只用来核对证据包。直接按仓单 ID 审计取的是最新高度，手上的状态根对不到那个高度。
  const trusted = file ? root : "";
  const ready = (file || isHash(assetId)) && (!trusted || isHash(trusted));

  return (
    <Modal
      title={m.docs.tools.audit.title}
      onClose={onClose}
      wide={!!result}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              {m.docs.audit.again}
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              {m.common.done}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {m.common.cancel}
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={!ready || busy}
              onClick={() => void run(() => t.call("asset.audit", { asset_id: file ? undefined : assetId, file: file || undefined, root: trusted || undefined, out: out || undefined }))}
            >
              {busy ? m.docs.audit.busy : m.docs.audit.start}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title={m.docs.audit.ok}>
            {m.docs.audit.okText(result.steps.length)}
          </Verdict>
          <ol className="divide-y divide-line rounded-control border border-line">
            {result.steps.map((s) => (
              <li key={s.txid} className="grid gap-x-4 gap-y-1 px-4 py-2.5 text-sm sm:grid-cols-[4.5rem_1fr_auto] sm:items-center">
                <span className="font-medium">{txTypeLabel(s.type)}</span>
                <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                  <Who address={s.sender} />
                  <SigAlgList algs={s.sig_algs} showBytes={false} />
                </span>
                <span className="num text-fg-3" title={formatTime(s.time_ms)}>
                  {m.docs.audit.at(s.height, s.size)}
                </span>
              </li>
            ))}
          </ol>
          <Rows>
            <Row label={m.docs.asset}>
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Row>
            <Row label={m.docs.audit.evidence}>
              <span className="num">
                {m.docs.audit.evidenceText(result.tx_bytes, result.sig_bytes)}
              </span>
              <span className="block text-fg-3">{m.docs.audit.headers(result.headers)}</span>
            </Row>
            <Row label={m.docs.stateRoot}>
              <HashText value={result.state_root} head={12} tail={8} />
            </Row>
            <Row label={m.docs.basis}>
              <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
            </Row>
            {result.out && (
              <Row label={m.docs.audit.bundle}>
                <span className="selectable font-mono text-[0.8rem] break-all">{result.out}</span>
              </Row>
            )}
          </Rows>
        </div>
      ) : (
        <div className="grid gap-4">
          <FormField label={m.docs.audit.assetId} error={!file && assetId && !isHash(assetId) ? m.docs.audit.assetIdInvalid : undefined}>
            <textarea
              value={file ? "" : assetId}
              onChange={(e) => (setFile(""), setAssetId(e.target.value.replace(/\s+/g, "").toLowerCase()))}
              disabled={!!file}
              rows={2}
              spellCheck={false}
              placeholder={file ? m.docs.audit.usingFile : m.docs.audit.assetIdPlaceholder}
              className="input resize-none font-mono text-[0.84rem] break-all disabled:opacity-50"
            />
          </FormField>
          <div className="flex flex-wrap items-center gap-3 text-sm">
            <button type="button" className="btn btn-sm" onClick={() => void t.pickOpenPath(m.docs.audit.pickFileTitle).then((p) => p && setFile(p))}>
              <FolderOpen size={14} />
              {m.docs.audit.pickFile}
            </button>
            {file && (
              <>
                <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span>
                <button type="button" className="link text-fg-2" onClick={() => setFile("")}>
                  {m.docs.audit.dropFile}
                </button>
              </>
            )}
          </div>
          {file ? (
            <RootField value={root} onChange={setRoot} />
          ) : (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <button type="button" className="btn btn-sm" onClick={() => void t.pickSavePath(m.docs.audit.bundleFile(assetId.slice(0, 8))).then((p) => p && setOut(p))}>
                {m.docs.audit.saveBundle}
              </button>
              {out && <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{out}</span>}
            </div>
          )}
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </Modal>
  );
}

export function ProofCheckModal({ onClose }: { onClose: () => void }) {
  const m = useM();
  const { t } = useWallet();
  const [file, setFile] = useState("");
  const [root, setRoot] = useState("");
  const { busy, error, result, run, reset } = useRun<ProofInfo>();
  return (
    <Modal
      title={m.docs.proof.title}
      onClose={onClose}
      footer={
        result ? (
          <>
            <button type="button" className="btn" onClick={reset}>
              {m.docs.proof.again}
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
              {m.common.done}
            </button>
          </>
        ) : (
          <>
            <button type="button" className="btn" onClick={onClose}>
              {m.common.cancel}
            </button>
            <button type="button" className="btn btn-primary" disabled={!file || (!!root && !isHash(root)) || busy} onClick={() => void run(() => t.call("proof.verify", { file, root: root || undefined }))}>
              {busy ? m.docs.proof.busy : m.docs.proof.check}
            </button>
          </>
        )
      }
    >
      {result ? (
        <div className="grid gap-4">
          <Verdict ok={result.valid} title={m.docs.proof.ok}>
            {result.exists ? m.docs.proof.existsText(result.height) : m.docs.proof.absentText(result.height)}
          </Verdict>
          <Rows>
            {result.asset && (
              <>
                <Row label={m.docs.asset}>
                  <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                    <HashText value={result.asset.id} head={12} tail={8} />
                    <TierBadge tier={result.asset.tier} />
                  </span>
                </Row>
                <Row label={m.docs.proof.holder}>
                  <Who address={result.asset.holder} />
                </Row>
                <Row label={m.docs.proof.status}>{statusLabel(result.asset.status)}</Row>
              </>
            )}
            {result.account && (
              <>
                <Row label={m.docs.proof.account}>
                  <Who address={result.account.address} />
                </Row>
                <Row label={m.docs.proof.balance}>
                  <Money value={result.account.balance} />
                </Row>
              </>
            )}
            <Row label={m.docs.stateRoot}>
              <HashText value={result.state_root} head={12} tail={8} />
            </Row>
            <Row label={m.docs.proof.size}>
              <span className="num">{formatBytes(result.proof_bytes)}</span>
            </Row>
            {result.anchor && (
              <Row label={m.docs.basis}>
                <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
              </Row>
            )}
          </Rows>
        </div>
      ) : (
        <div className="grid gap-4">
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn" onClick={() => void t.pickOpenPath(m.docs.proof.pickTitle).then((p) => p && setFile(p))}>
              <FolderOpen size={15} />
              {m.docs.proof.pick}
            </button>
            {file && <span className="selectable min-w-0 font-mono text-[0.8rem] break-all text-fg-2">{file}</span>}
          </div>
          <RootField value={root} onChange={setRoot} />
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </Modal>
  );
}
