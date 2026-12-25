// 所有交易共用的流程：填表 → 摘要 → 签名 → 结果。
// “签名”这一步逐个列出要带的签名：SLH-DSA 比较慢，过程看得见。
import { formatBytes, formatInt, formatTime, retentionLabel, sigAlg, sigAlgRole, timeAgo, txTypeLabel, type TxType } from "@eondeed/sdk";
import { cx, HashText, SizeBar, TierBadge } from "@eondeed/ui";
import { useQueryClient } from "@tanstack/react-query";
import { Check, CircleCheckBig, CircleX, ExternalLink, LoaderCircle } from "lucide-react";
import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { useM } from "./i18n";
import { errorText, Field, Fields, Modal, Money, Notice, PageFrame, Who } from "./kit";
import { useExplorer, useOverlay } from "./overlay";
import { ReceiptView } from "./receiptview";
import { useWallet } from "./store";
import type { Activity, Confirmation, Preview, ProgressEvent, Sent, TxRequest, WalletError } from "./types";

export interface FormStep {
  label: string;
  body: ReactNode;
  /** 这一步填完了，可以继续。 */
  ready: boolean;
  /** 点“继续”时再检查一次。返回 false 就留在这一步，由这一步自己指出哪里不对。 */
  check?: () => boolean;
  /** 放在按钮那一行另一头的次要操作。 */
  aside?: ReactNode;
}

type Phase = "form" | "summary" | "signing" | "done" | "failed";

export function TxWizard({
  title,
  formSteps = [],
  request,
  onClose,
  warning,
  summaryNote,
  doneNote,
  onSent,
  page = false,
}: {
  title: string;
  formSteps?: FormStep[];
  /** 按当前填的内容组出请求。 */
  request: () => TxRequest;
  onClose: () => void;
  /** 签之前一定要看到的警告，放在摘要最前面，窗口再矮也不用滚动。 */
  warning?: string;
  /** 摘要后面的补充说明。 */
  summaryNote?: ReactNode;
  /** 交易被节点接受之后显示的补充说明。 */
  doneNote?: (sent: Sent) => ReactNode;
  /** 交易被节点接受之后调用一次，哪怕这时已经离开了这个流程。 */
  onSent?: () => void;
  /** 占整页，不用弹窗。 */
  page?: boolean;
}) {
  const m = useM();
  const { t, on, toast } = useWallet();
  const qc = useQueryClient();
  const [formAt, setFormAt] = useState(0);
  const [phase, setPhase] = useState<Phase>(formSteps.length ? "form" : "summary");
  // 摘要和产生它的请求成对保存。签名前不再从可能已变化的表单或设置组装请求。
  const [reviewed, setReviewed] = useState<{ input: TxRequest; preview: Preview } | null>(null);
  const preview = reviewed?.preview;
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
    setReviewed(null);
    setError(null);
    setAck(false);
    try {
      const input = request();
      const preview = await t.call("tx.preview", input);
      setReviewed({ input, preview });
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

  // 签名时不能走开，不然看不到结果。
  const { setBusy: holdNav } = useOverlay();
  const hold = page && phase === "signing";
  useEffect(() => {
    holdNav(hold);
    return () => holdNav(false);
  }, [hold, holdNav]);

  async function sign() {
    if (!reviewed) return;
    setPhase("signing");
    setStage("signing");
    setSignMs(null);
    setError(null);
    try {
      const res = await t.call("tx.send", { ...reviewed.input, doc_hash: reviewed.preview.doc_hash }, { onRequestId: (id) => (requestId.current = id) });
      onSent?.();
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
    const next = () => {
      if (cur.check && !cur.check()) return;
      if (last) void review();
      else (setError(null), setFormAt(formAt + 1));
    };
    // 在输入框里按回车等于点“继续”。整页的表单项目多，回车不提交。输入法正在选字时的回车不算。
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
      <div className="grid gap-5" inert={busy} aria-busy={busy} onKeyDown={page ? undefined : onEnter}>
        {cur.body}
        {error && <Notice tone="bad">{errorText(error)}</Notice>}
      </div>
    );
    footer = (
      <>
        {formAt > 0 && (
          <button type="button" className="btn" disabled={busy} onClick={() => (setError(null), setFormAt(formAt - 1))}>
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
        {cur.aside && <span inert={busy} className="ml-auto">{cur.aside}</span>}
      </>
    );
  } else if (phase === "summary") {
    const blocked = !preview || !preview.enough || (unresolved.length > 0 && !ack);
    body = preview ? (
      <div className="grid gap-6">
        {unresolved.length > 0 && <Unresolved items={unresolved} ack={ack} onAck={setAck} />}
        {!preview.enough && (
          <Notice tone="bad">
            {m.flow.notEnough(<Money value={preview.total} />, <Money value={preview.balance} />)}
          </Notice>
        )}
        {preview.omits_required_sig && (
          <Notice tone="warn">{m.flow.omits}</Notice>
        )}
        {warning && <Notice tone="warn">{warning}</Notice>}
        <Summary p={preview} />
        {preview.document !== undefined && <ReceiptView doc={preview.document} files={preview.files} />}
        {summaryNote}
      </div>
    ) : error ? (
      <Notice tone="bad">{errorText(error)}</Notice>
    ) : (
      <p className="py-6 text-fg-2">{m.flow.fetching}</p>
    );
    footer = (
      <>
        {formSteps.length > 0 ? (
          <button type="button" className="btn" disabled={busy} onClick={() => (setError(null), setPhase("form"))}>
            {m.common.back}
          </button>
        ) : (
          <button type="button" className="btn" onClick={onClose}>
            {m.common.cancel}
          </button>
        )}
        {error ? (
          <button type="button" className="btn btn-primary" onClick={() => void review()}>{m.common.reload}</button>
        ) : (
          <button type="button" className="btn btn-primary" disabled={blocked} onClick={() => void sign()}>
            {m.flow.signAndSubmit}
          </button>
        )}
        {/* 整页的摘要很长，按钮为什么是灰的，原因在最上面。 */}
        {page && preview && blocked && (
          <button type="button" className="link text-fg-2" onClick={() => document.querySelector("main")?.scrollTo({ top: 0, behavior: "smooth" })}>
            {m.flow.seeNotice}
          </button>
        )}
      </>
    );
  } else if (phase === "signing") {
    body = preview && <SignProgress sigs={preview.sigs.map((s) => s.alg)} stage={stage} signMs={signMs} />;
  } else if (phase === "done" && sent) {
    body = (
      <div className="grid gap-6">
        <Outcome
          icon={
            confirmed ? <CircleCheckBig aria-hidden size={30} className="text-ok" /> : <LoaderCircle aria-hidden size={30} className="animate-spin text-fg-2" />
          }
          title={confirmed ? m.flow.confirmed : m.flow.waiting}
          text={confirmed ? m.flow.confirmedAt(confirmed.height ?? 0) : page ? m.flow.canLeave : m.flow.canClose}
        />
        <Fields>
          <Field label={m.flow.txid}>
            <HashText value={sent.txid} head={14} tail={10} />
          </Field>
          {sent.asset_id && (
            <Field label={m.flow.assetId}>
              <HashText value={sent.asset_id} head={14} tail={10} />
            </Field>
          )}
          <Field label={m.flow.size}>
            <span className="num">{formatBytes(sent.size)}</span>
            <span className="ml-3 text-fg-2">{m.flow.signTook(sent.sign_ms)}</span>
          </Field>
          <Field label={m.common.fee}>
            <Money value={sent.fee} />
          </Field>
        </Fields>
        {doneNote?.(sent)}
      </div>
    );
    footer = (
      <>
        <button type="button" className="btn" onClick={() => explorer(`/tx/${sent.txid}`)}>
          <ExternalLink size={17} />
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
      <div className="grid gap-6">
        <Outcome
          icon={<CircleX aria-hidden size={30} className="text-bad" />}
          title={rejected ? m.flow.rejected : error?.code === "uncertain" ? m.flow.uncertain : m.flow.notSent}
          text={rejected ? m.flow.rejectedText : error?.code === "uncertain" ? m.flow.uncertainText : m.flow.notSentText}
        />
        <Notice tone="bad">
          <span className="selectable">{errorText(error)}</span>
        </Notice>
      </div>
    );
    footer = (
      <>
        {error?.code !== "uncertain" && (
          // 摘要重新取：没签成，可能正是因为序号、余额或附件在这期间变了。
          <button type="button" className="btn" onClick={() => (setPhase("summary"), void review())}>
            {m.flow.revise}
          </button>
        )}
        <button type="button" className="btn btn-primary" data-autofocus onClick={onClose}>
          {m.common.close}
        </button>
      </>
    );
  }

  if (page) {
    return (
      <PageFrame title={title} steps={steps} step={at} footer={footer}>
        {body}
      </PageFrame>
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
      <p className="font-semibold">{m.flow.earlier(items.length)}</p>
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
      <label className="mt-3.5 flex items-start gap-3 border-t border-warn/25 pt-3">
        <input type="checkbox" checked={ack} onChange={(e) => onAck(e.target.checked)} className="mt-[0.3em] size-4 shrink-0 accent-[var(--text)]" />
        <span>{m.flow.earlierAck}</span>
      </label>
    </Notice>
  );
}

/** 结果：图标、一句话的结论、一句说明。 */
function Outcome({ icon, title, text }: { icon: ReactNode; title: string; text: string }) {
  return (
    <div className="flex items-start gap-3.5">
      <span className="mt-px shrink-0">{icon}</span>
      <div className="min-w-0">
        <p className="heading t-2">{title}</p>
        <p className="mt-1.5 text-fg-2">{text}</p>
      </div>
    </div>
  );
}

/** 签名之前给用户看的摘要。这一页不精简，字段一项都不能少：发给谁、多少、要带哪些签名、多长、多少手续费。 */
export function Summary({ p }: { p: Preview }) {
  const m = useM();
  const algs = p.sigs.map((s) => s.alg);
  return (
    <Fields>
      <Field label={m.flow.op}>
        <span className="font-semibold">{txTypeLabel(p.type)}</span>
      </Field>
      <Field label={m.flow.account}>
        <Who address={p.sender} className="max-w-full flex-wrap" />
      </Field>
      {p.to && (
        <Field label={p.kind === "pay" ? m.flow.payee : p.kind === "issue" ? m.flow.holder : m.flow.transferee}>
          <Who address={p.to} className="max-w-full flex-wrap" />
        </Field>
      )}
      {p.amount && (
        <Field label={m.flow.amount}>
          <Money value={p.amount} className="heading t-3" />
        </Field>
      )}
      {p.asset_id && (
        <Field label={m.flow.asset}>
          <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-1">
            <HashText value={p.asset_id} head={10} tail={8} />
            {p.tier && <TierBadge tier={p.tier} />}
          </span>
        </Field>
      )}
      {p.retention_days !== undefined && p.retention_days > 0 && (
        <Field label={m.flow.retention}>
          <span className="num">{m.flow.days(p.retention_days)}</span>
          <span className="ml-3 text-fg-2">{m.flow.about(retentionLabel(p.retention_days))}</span>
        </Field>
      )}
      {p.asset_version !== undefined && (
        <Field label={m.flow.version}>
          <span className="num">{m.flow.versionChange(p.asset_version, p.asset_version + 1)}</span>
        </Field>
      )}
      <Field label={m.flow.sigs}>
        <ul className="grid gap-1">
          {p.sigs.map((s) => (
            <li key={s.alg} className="flex items-baseline gap-2">
              <span aria-hidden className={cx("size-2 shrink-0 rounded-full", s.alg === "ML-DSA-44" ? "bg-mldsa" : "bg-slhdsa")} />
              <span>{sigAlg(s.alg).short}</span>
              <span className="num text-fg-2">{formatBytes(s.bytes)}</span>
            </li>
          ))}
        </ul>
      </Field>
      <Field label={m.flow.txSize}>
        <div className="max-w-xs">
          <span className="num">{formatBytes(p.size)}</span>
          <SizeBar size={p.size} sigAlgs={algs} max={13_200} className="mt-1.5" />
        </div>
      </Field>
      <Field label={m.common.fee}>
        <Money value={p.fee} />
        <span className="ml-3 text-fg-2">{m.flow.feeNote}</span>
      </Field>
    </Fields>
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
    <div>
      <ol className="divide-y divide-line-strong border-y border-line-strong">
        {rows.map((r) => (
          <li key={r.key} className="flex items-center gap-3.5 py-3.5">
            <span className="grid size-6 shrink-0 place-items-center">
              {r.state === "done" ? (
                <Check size={20} className="text-ok" />
              ) : r.state === "doing" ? (
                <LoaderCircle size={20} className="animate-spin" />
              ) : (
                <span className="size-2 rounded-full bg-line-strong" />
              )}
            </span>
            <span className={cx("flex-1", r.state === "todo" ? "text-fg-2" : "font-medium")}>{r.label}</span>
            {r.note && <span className="text-fg-2">{r.note}</span>}
          </li>
        ))}
      </ol>
      <p className="mt-4 min-h-6 text-fg-2" aria-live="polite">
        {signMs !== null ? m.flow.signed(signMs) : sigs.length > 1 ? m.flow.slowSig : ""}
      </p>
    </div>
  );
}
