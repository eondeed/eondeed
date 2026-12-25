// 所有交易共用的流程：填表 → 摘要 → 签名 → 结果。
// “签名”这一步逐个列出要带的签名：SLH-DSA 比较慢，过程看得见。
import { formatBytes, formatInt, formatTime, retentionLabel, sigAlg, sigAlgRole, timeAgo, txTypeLabel, type TxType } from "@eondeed/sdk";
import { cx, HashText, SizeBar, TierBadge } from "@eondeed/ui";
import { useQueryClient } from "@tanstack/react-query";
import { Check, CircleCheckBig, CircleX, ExternalLink, LoaderCircle } from "lucide-react";
import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useM } from "./i18n";
import { errorText, Modal, Money, Notice, Who } from "./kit";
import { useExplorer } from "./overlay";
import { useWallet } from "./store";
import type { Activity, Confirmation, Preview, ProgressEvent, Sent, TxRequest, WalletError } from "./types";

export interface FormStep {
  label: string;
  body: ReactNode;
  /** 这一步填完了，可以继续。 */
  ready: boolean;
}

type Phase = "form" | "summary" | "signing" | "done" | "failed";

export function TxWizard({
  title,
  formSteps = [],
  request,
  onClose,
  summaryNote,
  doneNote,
}: {
  title: string;
  formSteps?: FormStep[];
  /** 按当前填的内容组出请求。 */
  request: () => TxRequest;
  onClose: () => void;
  /** 摘要页上额外的提醒。 */
  summaryNote?: ReactNode;
  /** 交易被节点接受之后显示的补充说明。 */
  doneNote?: (sent: Sent) => ReactNode;
}) {
  const m = useM();
  const { t, on, toast } = useWallet();
  const qc = useQueryClient();
  const [formAt, setFormAt] = useState(0);
  const [phase, setPhase] = useState<Phase>(formSteps.length ? "form" : "summary");
  const [preview, setPreview] = useState<Preview | null>(null);
  /** 用户看过之前断线的那几笔，仍要再发。 */
  const [ack, setAck] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<WalletError | null>(null);
  const [stage, setStage] = useState<ProgressEvent["stage"] | null>(null);
  const [signMs, setSignMs] = useState<number | null>(null);
  const [sent, setSent] = useState<Sent | null>(null);
  const [confirmed, setConfirmed] = useState<Confirmation | null>(null);
  const requestId = useRef<number | null>(null);

  const steps = [...formSteps.map((s) => s.label), m.flow.summary, m.flow.sign, m.flow.result];
  const at = phase === "form" ? formAt : formSteps.length + (phase === "summary" ? 0 : phase === "signing" ? 1 : 2);

  async function review() {
    setBusy(true);
    setError(null);
    setAck(false);
    try {
      setPreview(await t.call("tx.preview", request()));
      setPhase("summary");
    } catch (e) {
      setError(e as WalletError);
    } finally {
      setBusy(false);
    }
  }

  // 没有表单的流程（登记、核销）一打开就取摘要。
  const started = useRef(false);
  useEffect(() => {
    if (!formSteps.length && !started.current) {
      started.current = true;
      void review();
    }
  });

  useEffect(
    () =>
      on("tx.progress", (p) => {
        if (p.request_id !== requestId.current) return;
        setStage(p.stage);
        if (p.sign_ms !== undefined) setSignMs(p.sign_ms);
      }),
    [on],
  );
  useEffect(
    () =>
      on("tx.confirmed", (c) => {
        if (sent && c.txid === sent.txid) setConfirmed(c);
      }),
    [on, sent],
  );

  async function sign() {
    setPhase("signing");
    setStage("signing");
    setSignMs(null);
    setError(null);
    try {
      const res = await t.call("tx.send", request(), { onRequestId: (id) => (requestId.current = id) });
      setSent(res);
      setPhase("done");
    } catch (e) {
      const err = e as WalletError;
      // 账户在这期间被锁上了：回到摘要，让外面的锁屏接手。
      setError(err);
      setPhase("failed");
    }
    // 被拒绝、断线的也会记进活动里。
    void qc.invalidateQueries({ queryKey: ["activity"] });
  }

  function close() {
    if (sent && !confirmed) toast("info", m.flow.submittedToast);
    onClose();
  }

  const explorer = useExplorer();
  const unresolved = preview?.unresolved ?? [];

  let body: ReactNode;
  let footer: ReactNode;
  if (phase === "form") {
    const cur = formSteps[formAt]!;
    const last = formAt === formSteps.length - 1;
    const next = () => (last ? void review() : (setError(null), setFormAt(formAt + 1)));
    // 在输入框里按回车等于点“继续”。输入法正在选字时的回车不算。
    const onEnter = (e: KeyboardEvent<HTMLDivElement>) => {
      if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing || e.keyCode === 229) return;
      const el = e.target as HTMLElement;
      const typing =
        (el instanceof HTMLInputElement && !["checkbox", "radio", "button", "submit"].includes(el.type)) ||
        (el instanceof HTMLTextAreaElement && el.dataset.singleLine !== undefined);
      if (!typing) return;
      e.preventDefault();
      if (cur.ready && !busy) next();
    };
    body = (
      <div className="grid gap-4" onKeyDown={onEnter}>
        {cur.body}
        {error && <Notice tone="bad">{errorText(error)}</Notice>}
      </div>
    );
    footer = (
      <>
        {formAt > 0 && (
          <button type="button" className="btn" onClick={() => (setError(null), setFormAt(formAt - 1))}>
            {m.common.back}
          </button>
        )}
        <button
          type="button"
          className="btn btn-primary"
          disabled={!cur.ready || busy}
          onClick={next}
        >
          {busy ? m.flow.checking : m.common.next}
        </button>
      </>
    );
  } else if (phase === "summary") {
    body = preview ? (
      <div className="grid gap-4">
        {unresolved.length > 0 && <Unresolved items={unresolved} ack={ack} onAck={setAck} />}
        <Summary p={preview} />
        {summaryNote}
        {preview.omits_required_sig && (
          <Notice tone="warn">{m.flow.omits}</Notice>
        )}
        {!preview.enough && (
          <Notice tone="bad">
            {m.flow.notEnough(<Money value={preview.total} />, <Money value={preview.balance} />)}
          </Notice>
        )}
      </div>
    ) : error ? (
      <Notice tone="bad">{errorText(error)}</Notice>
    ) : (
      <p className="py-10 text-center text-fg-2">{m.flow.fetching}</p>
    );
    footer = (
      <>
        {formSteps.length > 0 ? (
          <button type="button" className="btn" onClick={() => setPhase("form")}>
            {m.common.back}
          </button>
        ) : (
          <button type="button" className="btn" onClick={onClose}>
            {m.common.cancel}
          </button>
        )}
        <button type="button" className="btn btn-primary" disabled={!preview || !preview.enough || (unresolved.length > 0 && !ack)} onClick={() => void sign()}>
          {m.flow.signAndSubmit}
        </button>
      </>
    );
  } else if (phase === "signing") {
    body = preview && <SignProgress sigs={preview.sigs.map((s) => s.alg)} stage={stage} signMs={signMs} />;
  } else if (phase === "done" && sent) {
    body = (
      <div className="grid gap-4">
        <div className="flex items-start gap-3">
          {confirmed ? (
            <CircleCheckBig aria-hidden size={28} className="mt-0.5 shrink-0 text-ok" />
          ) : (
            <LoaderCircle aria-hidden size={28} className="mt-0.5 shrink-0 animate-spin text-fg-2" />
          )}
          <div>
            <p className="text-lg font-medium">{confirmed ? m.flow.confirmed : m.flow.waiting}</p>
            <p className="mt-0.5 text-sm text-fg-2">
              {confirmed ? m.flow.confirmedAt(confirmed.height ?? 0) : m.flow.canClose}
            </p>
          </div>
        </div>
        <dl className="grid gap-2.5 rounded-control border border-line bg-sunken p-4 text-sm">
          <Row label={m.flow.txid}>
            <HashText value={sent.txid} head={14} tail={10} />
          </Row>
          {sent.asset_id && (
            <Row label={m.flow.assetId}>
              <HashText value={sent.asset_id} head={14} tail={10} />
            </Row>
          )}
          <Row label={m.flow.size}>
            <span className="num">{formatBytes(sent.size)}</span>
            <span className="ml-2 text-fg-3">{m.flow.signTook(sent.sign_ms)}</span>
          </Row>
          <Row label={m.common.fee}>
            <Money value={sent.fee} />
          </Row>
        </dl>
        {doneNote?.(sent)}
      </div>
    );
    footer = (
      <>
        <button type="button" className="btn" onClick={() => explorer(`/tx/${sent.txid}`)}>
          <ExternalLink size={15} />
          {m.common.viewInExplorer}
        </button>
        <button type="button" className="btn btn-primary" data-autofocus onClick={close}>
          {m.common.done}
        </button>
      </>
    );
  } else {
    const rejected = error?.code === "rejected";
    body = (
      <div className="grid gap-4">
        <div className="flex items-start gap-3">
          <CircleX aria-hidden size={28} className="mt-0.5 shrink-0 text-bad" />
          <div>
            <p className="text-lg font-medium">
              {rejected ? m.flow.rejected : error?.code === "uncertain" ? m.flow.uncertain : m.flow.notSent}
            </p>
            <p className="mt-0.5 text-sm text-fg-2">
              {rejected ? m.flow.rejectedText : error?.code === "uncertain" ? m.flow.uncertainText : m.flow.notSentText}
            </p>
          </div>
        </div>
        <Notice tone="bad">
          <span className="selectable">{errorText(error)}</span>
        </Notice>
      </div>
    );
    footer = (
      <>
        {error?.code !== "uncertain" && (
          <button type="button" className="btn" onClick={() => (setError(null), setPhase(preview ? "summary" : "form"))}>
            {m.flow.revise}
          </button>
        )}
        <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
          {m.common.close}
        </button>
      </>
    );
  }

  return (
    <Modal title={title} onClose={close} steps={steps} step={at} footer={footer} locked={phase === "signing"}>
      {body}
    </Modal>
  );
}

/**
 * 之前提交后没有等到答复的交易（断了线，或者钱包中途被关掉），和现在向节点问到的结果。放在摘要最前面，勾选之后才能签名：
 * 上一笔其实已经生效的话，再签一次就是另一笔，会付两次款或签发两张仓单。
 */
function Unresolved({ items, ack, onAck }: { items: Activity[]; ack: boolean; onAck: (v: boolean) => void }) {
  const m = useM();
  return (
    <Notice tone="warn">
      <p className="font-medium">{m.flow.earlier(items.length)}</p>
      <ul className="mt-2 grid gap-2.5">
        {items.map((a) => (
          <li key={a.txid}>
            <span className="flex flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
              <span>{txTypeLabel(a.kind.toUpperCase() as TxType)}</span>
              {a.amount && <Money value={a.amount} className="font-medium" />}
              {a.to && <Who address={a.to} />}
              <span className="text-fg-2" title={formatTime(a.time_ms)}>
                {timeAgo(a.time_ms)}
              </span>
            </span>
            <span className="mt-0.5 block">{a.status === "rejected" ? null : m.flow.earlierNow[a.status]}</span>
          </li>
        ))}
      </ul>
      <label className="mt-3 flex items-start gap-2.5 border-t border-warn/25 pt-2.5">
        <input type="checkbox" checked={ack} onChange={(e) => onAck(e.target.checked)} className="mt-1 size-4 shrink-0 accent-[var(--text)]" />
        <span>{m.flow.earlierAck}</span>
      </label>
    </Notice>
  );
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[7rem_1fr] items-baseline gap-3">
      <dt className="text-fg-2">{label}</dt>
      <dd className="min-w-0">{children}</dd>
    </div>
  );
}

/** 签名之前给用户看的摘要。这一页不精简，字段一项都不能少：发给谁、多少、要带哪些签名、多长、多少手续费。 */
export function Summary({ p }: { p: Preview }) {
  const m = useM();
  const algs = p.sigs.map((s) => s.alg);
  return (
    <dl className="grid gap-3 text-[0.95rem]">
      <Row label={m.flow.op}>
        <span className="font-medium">{txTypeLabel(p.type)}</span>
      </Row>
      <Row label={m.flow.account}>
        <Who address={p.sender} className="max-w-full flex-wrap" />
      </Row>
      {p.to && (
        <Row label={p.kind === "pay" ? m.flow.payee : p.kind === "issue" ? m.flow.holder : m.flow.transferee}>
          <Who address={p.to} className="max-w-full flex-wrap" />
        </Row>
      )}
      {p.amount && (
        <Row label={m.flow.amount}>
          <Money value={p.amount} className="text-lg font-medium" />
        </Row>
      )}
      {p.asset_id && (
        <Row label={m.flow.asset}>
          <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
            <HashText value={p.asset_id} head={10} tail={8} />
            {p.tier && <TierBadge tier={p.tier} />}
          </span>
        </Row>
      )}
      {p.retention_days !== undefined && p.retention_days > 0 && (
        <Row label={m.flow.retention}>
          <span className="num">{m.flow.days(p.retention_days)}</span>
          <span className="ml-2 text-fg-3">{m.flow.about(retentionLabel(p.retention_days))}</span>
        </Row>
      )}
      {p.asset_version !== undefined && (
        <Row label={m.flow.version}>
          <span className="num">{m.flow.versionChange(p.asset_version, p.asset_version + 1)}</span>
        </Row>
      )}
      <div className="my-1 border-t border-line" />
      <Row label={m.flow.sigs}>
        <ul className="grid gap-1">
          {p.sigs.map((s) => (
            <li key={s.alg} className="flex items-baseline gap-2">
              <span aria-hidden className={cx("size-2 shrink-0 rounded-full", s.alg === "ML-DSA-44" ? "bg-mldsa" : "bg-slhdsa")} />
              <span>{sigAlg(s.alg).short}</span>
              <span className="num text-fg-3">{formatBytes(s.bytes)}</span>
            </li>
          ))}
        </ul>
      </Row>
      <Row label={m.flow.txSize}>
        <div className="max-w-xs">
          <span className="num">{formatBytes(p.size)}</span>
          <SizeBar size={p.size} sigAlgs={algs} max={13_200} className="mt-1.5" />
        </div>
      </Row>
      <Row label={m.common.fee}>
        <Money value={p.fee} />
        <span className="ml-2 text-sm text-fg-3">{m.flow.feeNote}</span>
      </Row>
    </dl>
  );
}

type RowState = "todo" | "doing" | "done";

/**
 * 签名进度。两种签名在后台是一起签的，所以它们同时开始、同时结束；
 * ML-DSA-44 只要几毫秒，时间几乎都花在 SLH-DSA 上。
 */
export function SignProgress({ sigs, stage, signMs }: { sigs: string[]; stage: ProgressEvent["stage"] | null; signMs: number | null }) {
  const m = useM();
  const signing: RowState = stage === "signing" ? "doing" : stage ? "done" : "todo";
  const submitting: RowState = stage === "submitting" ? "doing" : "todo";
  const rows: { key: string; label: ReactNode; note?: string; state: RowState }[] = [
    ...sigs.map((alg) => ({
      key: alg,
      label: (
        <span className="inline-flex items-center gap-2">
          <span aria-hidden className={cx("size-2 rounded-full", alg === "ML-DSA-44" ? "bg-mldsa" : "bg-slhdsa")} />
          {m.flow.signWith(sigAlg(alg).short)}
        </span>
      ),
      note: sigAlgRole(alg) || undefined,
      state: signing,
    })),
    { key: "submit", label: m.flow.submitToNode, state: submitting },
  ];
  return (
    <div className="py-2">
      <ol className="grid gap-2">
        {rows.map((r) => (
          <li key={r.key} className="flex items-center gap-3 rounded-control border border-line bg-sunken px-4 py-3">
            <span className="grid size-6 shrink-0 place-items-center">
              {r.state === "done" ? (
                <Check size={18} className="text-ok" />
              ) : r.state === "doing" ? (
                <LoaderCircle size={18} className="animate-spin text-fg" />
              ) : (
                <span className="size-2 rounded-full bg-line-strong" />
              )}
            </span>
            <span className={cx("flex-1", r.state === "todo" && "text-fg-3")}>{r.label}</span>
            {r.note && <span className="text-sm text-fg-3">{r.note}</span>}
          </li>
        ))}
      </ol>
      <p className="mt-3 h-5 text-sm text-fg-3" aria-live="polite">
        {signMs !== null ? m.flow.signed(signMs) : sigs.length > 1 ? m.flow.slowSig : ""}
      </p>
    </div>
  );
}
