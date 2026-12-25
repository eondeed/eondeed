// 资料与审计：核验资料包、追加授权、审计仓单、校验证明文件。
// 这四件事都是“不靠节点的说法，自己验一遍”。
import { formatBytes, formatTime, isHash, statusLabel, txTypeLabel } from "@eondeed/sdk";
import { HashText, SigAlgList, TierBadge } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CircleCheckBig, CircleX, FolderOpen } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useM } from "../i18n";
import { errorText, Field, Fields, FormField, Modal, Money, Notice, PageFrame, PageHead, pickText, RecipientInput, Who } from "../kit";
import { useOverlay } from "../overlay";
import { FormSection } from "../receiptform";
import { ReceiptView } from "../receiptview";
import { useActive, useWallet } from "../store";
import type { AuditResult, DocGrantResult, DocVerifyResult, ProofInfo, WalletAsset } from "../types";

export function DocsPage() {
  const m = useM();
  const { openModal } = useOverlay();
  const tools = [
    { ...m.docs.tools.verify, to: "/docs/verify" },
    { ...m.docs.tools.grant, modal: { kind: "grant" } },
    { ...m.docs.tools.audit, modal: { kind: "audit" } },
    { ...m.docs.tools.proof, modal: { kind: "proof-check" } },
  ] as const;
  return (
    <>
      <PageHead title={m.docs.title} sub={m.docs.intro} />
      <section className="section">
        <ul className="tools">
          {tools.map((x) => (
            <li key={x.title}>
              <h2 className="heading t-3">{x.title}</h2>
              <p className="text-fg-2">{x.text}</p>
              {"to" in x ? (
                <Link to={x.to} className="btn" aria-label={x.title}>
                  {x.action}
                </Link>
              ) : (
                <button type="button" className="btn" aria-label={x.title} onClick={() => openModal(x.modal)}>
                  {x.action}
                </button>
              )}
            </li>
          ))}
        </ul>
      </section>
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
  tall = false,
}: {
  assetId: string;
  file: string;
  onAsset: (id: string) => void;
  onFile: (path: string) => void;
  tall?: boolean;
}) {
  const m = useM();
  const { t } = useWallet();
  const list = usePackaged();
  return (
    <div role="group" aria-label={m.docs.whichPackage} className="grid gap-3">
      {list.length > 0 && (
        <ul className="picker" data-tall={tall || undefined}>
          {list.map((a) => (
            <li key={a.id}>
              <button type="button" aria-pressed={a.id === assetId && !file} onClick={() => (onFile(""), onAsset(a.id))}>
                <TierBadge tier={a.tier} />
                <span className="num">{m.docs.retention(a.retention_days)}</span>
                <span className="ml-auto font-mono text-[0.86em] text-fg-2">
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
          <FolderOpen size={16} />
          {m.docs.pickPackage}
        </button>
        {file && <span className="selectable min-w-0 font-mono text-[0.86em] break-all text-fg-2">{file}</span>}
      </div>
    </div>
  );
}

function Verdict({ ok, title, children }: { ok: boolean; title: string; children?: ReactNode }) {
  const I = ok ? CircleCheckBig : CircleX;
  return (
    <div className="flex items-start gap-3.5">
      <I aria-hidden size={30} className={`mt-px shrink-0 ${ok ? "text-ok" : "text-bad"}`} />
      <div className="min-w-0">
        <p className="heading t-2">{title}</p>
        {children && <div className="mt-1.5 text-fg-2">{children}</div>}
      </div>
    </div>
  );
}

/** “填参数、跑一次、看结果”的公共部分。 */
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
      <input value={value} onChange={(e) => onChange(e.target.value.trim().toLowerCase())} spellCheck={false} aria-invalid={!!value && !isHash(value)} placeholder={m.docs.rootPlaceholder} className="input font-mono text-[0.86em]" />
    </FormField>
  );
}

// ---------------------------------------------------------------------------

/** 核验资料包。结果里列出整张仓单，所以占整页。地址里带着仓单 ID 的是从仓单抽屉过来的，直接验那一张。 */
export function VerifyPage() {
  const me = useActive();
  const { id = "" } = useParams();
  // 换了账户，或者换了一张，都重新开始。
  return <Verify key={`${me.name}:${id}`} id={id} />;
}

function Verify({ id }: { id: string }) {
  const m = useM();
  const me = useActive();
  const { t, toast } = useWallet();
  const { openDrawer } = useOverlay();
  const navigate = useNavigate();
  const [assetId, setAssetId] = useState(id);
  const [file, setFile] = useState("");
  const { busy, error, result, run, reset } = useRun<DocVerifyResult>();
  const args = { asset_id: assetId || undefined, package: file || undefined, as: me.name };
  const verify = () => void run(() => t.call("doc.verify", args));

  const started = useRef(false);
  useEffect(() => {
    if (!id || started.current) return;
    started.current = true;
    verify();
  });
  // 已经知道验哪一张，不用先把清单摆出来。没验成才摆出来，让人换一份。
  const direct = !!id && !result && error === null;
  // 带来的那一张不一定在这个账户的清单里。看得见选中了哪一份，才能点“核验”。
  const list = usePackaged();
  const picked = !!file || list.some((a) => a.id === assetId);

  /** 从哪里来回哪里去：从抽屉来的，回到那一页，把抽屉也打开。 */
  function leave() {
    if (!id) return void navigate("/docs");
    void navigate(-1);
    openDrawer({ kind: "asset", id });
  }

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

  async function saveFiles() {
    const dir = await t.pickFolder(m.docs.verify.saveFilesTitle);
    if (!dir) return;
    try {
      const r = await t.call("doc.verify", { ...args, files_dir: dir });
      toast("ok", m.docs.verify.filesSaved(r.saved_files?.length ?? 0, dir));
    } catch (e) {
      toast("bad", errorText(e));
    }
  }

  if (result) {
    return (
      <PageFrame
        title={m.docs.tools.verify.title}
        step={1}
        actions={
          <div className="flex flex-wrap gap-3">
            {!!result.files?.length && (
              <button type="button" className="btn" onClick={() => void saveFiles()}>
                {m.docs.verify.saveFiles}
              </button>
            )}
            <button type="button" className="btn" onClick={() => void exportDoc()}>
              {m.docs.verify.export}
            </button>
          </div>
        }
        footer={
          <>
            <button type="button" className="btn" onClick={() => (id ? void navigate("/docs/verify", { replace: true }) : reset())}>
              {m.docs.verify.again}
            </button>
            <button type="button" className="btn btn-primary" data-autofocus onClick={leave}>
              {m.common.done}
            </button>
          </>
        }
      >
        <div className="grid gap-6">
          <Verdict ok={result.valid} title={m.docs.verify.ok} />
          <Fields>
            <Field label={m.docs.asset}>
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Field>
            <Field label={m.docs.commitment}>
              <HashText value={result.commitment} head={12} tail={8} />
            </Field>
            <Field label={m.docs.basis}>
              <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
            </Field>
          </Fields>
          <ReceiptView doc={result.document} files={result.files} />
        </div>
      </PageFrame>
    );
  }
  return (
    <PageFrame
      title={m.docs.tools.verify.title}
      step={0}
      footer={
        <>
          <button type="button" className="btn" onClick={leave}>
            {m.common.cancel}
          </button>
          <button type="button" className="btn btn-primary" disabled={!picked || busy || direct} onClick={verify}>
            {busy || direct ? m.docs.verify.busy : m.docs.tools.verify.action}
          </button>
        </>
      }
    >
      <p className="lede">{m.docs.verify.as(<span className="text-fg">{me.name}</span>)}</p>
      {!direct && (
        <div className="mt-7 grid gap-5">
          <div>
            <FormSection title={m.docs.whichPackage}>
              <PackagePicker tall assetId={assetId} file={file} onAsset={setAssetId} onFile={setFile} />
            </FormSection>
          </div>
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </PageFrame>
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
        <div className="grid gap-6">
          <Verdict ok title={m.docs.grant.ok}>
            {m.docs.grant.okText(<Who address={result.granted_to} />, result.recipients.length)}
          </Verdict>
          <Notice tone="warn">
            {m.docs.grant.sendFile}
            <span className="selectable mt-1 block font-mono text-[0.86em] break-all">{result.package}</span>
          </Notice>
        </div>
      ) : (
        <div className="grid gap-6">
          <div className="grid gap-2">
            <span className="font-medium">{m.docs.whichPackage}</span>
            <PackagePicker assetId={assetId} file={file} onAsset={setAssetId} onFile={setFile} />
          </div>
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
        <div className="grid gap-6">
          <Verdict ok={result.valid} title={m.docs.audit.ok}>
            {m.docs.audit.okText(result.steps.length)}
          </Verdict>
          <ol className="divide-y divide-line-strong border-t border-line-strong">
            {result.steps.map((s) => (
              <li key={s.txid} className="grid grid-cols-[4.5rem_1fr_auto] items-center gap-x-4 gap-y-1 py-3">
                <span className="font-semibold">{txTypeLabel(s.type)}</span>
                <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                  <Who address={s.sender} />
                  <SigAlgList algs={s.sig_algs} showBytes={false} />
                </span>
                <span className="num text-fg-2" title={formatTime(s.time_ms)}>
                  {m.docs.audit.at(s.height, s.size)}
                </span>
              </li>
            ))}
          </ol>
          <Fields>
            <Field label={m.docs.asset}>
              <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                <HashText value={result.asset.id} head={12} tail={8} />
                <TierBadge tier={result.asset.tier} />
              </span>
            </Field>
            <Field label={m.docs.audit.evidence}>
              <span className="num">
                {m.docs.audit.evidenceText(result.tx_bytes, result.sig_bytes)}
              </span>
              <span className="block text-fg-2">{m.docs.audit.headers(result.headers)}</span>
            </Field>
            <Field label={m.docs.stateRoot}>
              <HashText value={result.state_root} head={12} tail={8} />
            </Field>
            <Field label={m.docs.basis}>
              <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
            </Field>
            {result.out && (
              <Field label={m.docs.audit.bundle}>
                <span className="selectable font-mono text-[0.86em] break-all">{result.out}</span>
              </Field>
            )}
          </Fields>
        </div>
      ) : (
        <div className="grid gap-6">
          <FormField label={m.docs.audit.assetId} error={!file && assetId && !isHash(assetId) ? m.docs.audit.assetIdInvalid : undefined}>
            <textarea
              value={file ? "" : assetId}
              onChange={(e) => (setFile(""), setAssetId(e.target.value.replace(/\s+/g, "").toLowerCase()))}
              disabled={!!file}
              rows={2}
              spellCheck={false}
              placeholder={file ? m.docs.audit.usingFile : m.docs.audit.assetIdPlaceholder}
              className="input resize-none font-mono text-[0.86em] break-all disabled:opacity-50"
            />
          </FormField>
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn btn-sm" onClick={() => void t.pickOpenPath(m.docs.audit.pickFileTitle).then((p) => p && setFile(p))}>
              <FolderOpen size={16} />
              {m.docs.audit.pickFile}
            </button>
            {file && (
              <>
                <span className="selectable min-w-0 font-mono text-[0.86em] break-all text-fg-2">{file}</span>
                <button type="button" className="link text-fg-2" onClick={() => setFile("")}>
                  {m.docs.audit.dropFile}
                </button>
              </>
            )}
          </div>
          {file ? (
            <RootField value={root} onChange={setRoot} />
          ) : (
            <div className="flex flex-wrap items-center gap-3">
              <button type="button" className="btn btn-sm" onClick={() => void t.pickSavePath(m.docs.audit.bundleFile(assetId.slice(0, 8))).then((p) => p && setOut(p))}>
                {m.docs.audit.saveBundle}
              </button>
              {out && <span className="selectable min-w-0 font-mono text-[0.86em] break-all text-fg-2">{out}</span>}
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
        <div className="grid gap-6">
          <Verdict ok={result.valid} title={m.docs.proof.ok}>
            {result.exists ? m.docs.proof.existsText(result.height) : m.docs.proof.absentText(result.height)}
          </Verdict>
          <Fields>
            {result.asset && (
              <>
                <Field label={m.docs.asset}>
                  <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
                    <HashText value={result.asset.id} head={12} tail={8} />
                    <TierBadge tier={result.asset.tier} />
                  </span>
                </Field>
                <Field label={m.docs.proof.holder}>
                  <Who address={result.asset.holder} />
                </Field>
                <Field label={m.docs.proof.status}>{statusLabel(result.asset.status)}</Field>
              </>
            )}
            {result.account && (
              <>
                <Field label={m.docs.proof.account}>
                  <Who address={result.account.address} />
                </Field>
                <Field label={m.docs.proof.balance}>
                  <Money value={result.account.balance} />
                </Field>
              </>
            )}
            <Field label={m.docs.stateRoot}>
              <HashText value={result.state_root} head={12} tail={8} />
            </Field>
            <Field label={m.docs.proof.size}>
              <span className="num">{formatBytes(result.proof_bytes)}</span>
            </Field>
            {result.anchor && (
              <Field label={m.docs.basis}>
                <span className="selectable">{pickText(result.anchor, result.anchor_en)}</span>
              </Field>
            )}
          </Fields>
        </div>
      ) : (
        <div className="grid gap-6">
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn" onClick={() => void t.pickOpenPath(m.docs.proof.pickTitle).then((p) => p && setFile(p))}>
              <FolderOpen size={17} />
              {m.docs.proof.pick}
            </button>
            {file && <span className="selectable min-w-0 font-mono text-[0.86em] break-all text-fg-2">{file}</span>}
          </div>
          <RootField value={root} onChange={setRoot} />
          {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
        </div>
      )}
    </Modal>
  );
}
