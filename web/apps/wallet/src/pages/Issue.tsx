// 签发仓单。内容多，占整页：持有人、存证期限、仓单内容和附件在同一页填，下一步核对，再签名。
import { isHash, retentionLabel, sigAlg } from "@eondeed/sdk";
import { cx, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Check } from "lucide-react";
import { useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";
import { useM } from "../i18n";
import { FormField, Notice, RecipientInput } from "../kit";
import { useOverlay } from "../overlay";
import { buildDoc, drafts, newIssue, problems, RECEIPT, touched, type IssueDraft } from "../receipt";
import { FilePicker, focusField, FormSection, ReceiptForm } from "../receiptform";
import { useActive, useWallet } from "../store";
import { TxWizard } from "../txflow";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";
const PRESETS = [90, 365, 1825, 3650, 7300];

export function IssuePage() {
  const me = useActive();
  const { key } = useLocation();
  // 换了账户，或者在结果页又点了一次“签发”，都重新开始。
  return <Issue key={`${me.name}:${key}`} />;
}

function Issue() {
  const m = useM();
  const me = useActive();
  const { t, info } = useWallet();
  const { openModal } = useOverlay();
  const navigate = useNavigate();
  const chain = useQuery({ queryKey: ["chain"], queryFn: () => t.call("chain.status") });
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const [d, setD] = useState<IssueDraft>(() => drafts.get(me.name) ?? newIssue());
  const [strict, setStrict] = useState(false);
  const [clearing, setClearing] = useState(false);
  const set = (patch: Partial<IssueDraft>) => setD((x) => ({ ...x, ...patch }));
  // 切到别的页面、自动上锁之后再回来，填过的都还在。
  useEffect(() => void drafts.set(me.name, d), [me.name, d]);

  const days = /^\d+$/.test(d.days) ? Number(d.days) : 0;
  const daysOk = days >= 1 && days <= info.max_retention_days;
  const threshold = chain.data?.params.dual_sig_min_days ?? 0;
  const dual = threshold > 0 && days >= threshold;
  const single = sigAlg(ML).sigBytes;
  const wrong = problems(RECEIPT, d.receipt);

  function check(): boolean {
    const first = !isHash(d.holder) ? "recipient" : !daysOk ? "days" : Object.keys(wrong)[0];
    if (!first) return true;
    setStrict(true);
    focusField(first);
    return false;
  }

  function clear() {
    setD(newIssue());
    setStrict(false);
    setClearing(false);
  }

  const form = (
    <div>
      <div className="grid gap-5 pb-7">
        <p className="lede">{m.receipt.note}</p>
        {acct.data && !acct.data.registered && (
          <Notice tone="warn">
            {m.issue.needRegister}
            <button type="button" className="link ml-1.5" onClick={() => openModal({ kind: "register" })}>
              {m.common.registerNow}
            </button>
          </Notice>
        )}
      </div>

      <FormSection title={m.issue.holder}>
        <div className="grid gap-4">
          <RecipientInput label={m.issue.to} required value={d.holder} onChange={(holder) => set({ holder })} missing={strict ? m.receipt.problem.required : undefined} />
          <button type="button" className="link w-fit" onClick={() => set({ holder: me.address })}>
            {m.issue.toSelf}
          </button>
        </div>
      </FormSection>

      <FormSection title={m.issue.retention}>
        <div className="grid gap-5">
          <FormField label={m.issue.days} required error={(d.days || strict) && !daysOk ? m.issue.daysInvalid(info.max_retention_days) : undefined}>
            <span className="flex flex-wrap items-center gap-3">
              <input
                data-field="days"
                value={d.days}
                onChange={(e) => set({ days: e.target.value.trim() })}
                inputMode="numeric"
                aria-required
                aria-invalid={(!!d.days || strict) && !daysOk}
                className="input num w-36"
              />
              <span className="text-fg-2">
                {m.issue.daysUnit}
                {daysOk && m.issue.aboutLabel(retentionLabel(days))}
              </span>
            </span>
          </FormField>
          <div className="flex flex-wrap gap-2">
            {PRESETS.map((p) => (
              <button key={p} type="button" onClick={() => set({ days: String(p) })} aria-pressed={days === p} className={cx("btn btn-sm", days === p && "border-fg-2 bg-line-strong")}>
                {retentionLabel(p)}
              </button>
            ))}
          </div>
          {/* 档位：期限一过阈值，就从单签变成双签。 */}
          <div className="grid grid-cols-2 gap-3" aria-live="polite">
            {(
              [
                { tier: "single", on: daysOk && !dual, when: threshold > 1 ? m.issue.below(threshold) : m.issue.always, bytes: single, algs: ML },
                { tier: "dual", on: daysOk && dual, when: threshold > 0 ? m.issue.atLeast(threshold) : m.issue.never, bytes: single + sigAlg(SLH).sigBytes, algs: m.issue.dualAlgs },
              ] as const
            ).map((o) => (
              <div key={o.tier} aria-current={o.on} className={cx("tile transition-colors", !o.on && "opacity-60")}>
                <div className="flex min-h-6 items-center justify-between gap-2">
                  <TierBadge tier={o.tier} />
                  {o.on && <Check aria-hidden size={19} />}
                </div>
                <p className="mt-3 font-semibold">{o.when}</p>
                <p className="mt-0.5">{o.algs}</p>
                <p className="num mt-0.5 text-fg-2">{m.issue.sigSize(o.bytes)}</p>
              </div>
            ))}
          </div>
          <p className="text-fg-2">{m.issue.tierFixed}</p>
        </div>
      </FormSection>

      <ReceiptForm template={RECEIPT} draft={d.receipt} onChange={(receipt) => set({ receipt })} problems={wrong} strict={strict} />

      <FormSection title={m.issue.files} optional>
        <FilePicker paths={d.files} onChange={(files) => set({ files })} />
      </FormSection>
    </div>
  );

  // 按钮那一行的另一头：清空要再问一次。
  const reset = !touched(d) ? null : clearing ? (
    <span className="flex flex-wrap items-center gap-3">
      <span className="text-fg-2">{m.issue.clearAsk}</span>
      <button type="button" className="btn btn-danger" onClick={clear}>
        {m.issue.clearYes}
      </button>
      <button type="button" className="btn" onClick={() => setClearing(false)}>
        {m.issue.clearNo}
      </button>
    </span>
  ) : (
    <button type="button" className="link text-fg-2" onClick={() => setClearing(true)}>
      {m.issue.clear}
    </button>
  );

  return (
    <TxWizard
      page
      title={m.issue.title}
      onClose={() => void navigate("/assets")}
      request={() => ({ kind: "issue", from: me.name, to: d.holder, days, doc: buildDoc(RECEIPT, d.receipt), files: d.files })}
      // 签出去的不再留作草稿，免得回来又签一张一样的。
      onSent={() => {
        drafts.delete(me.name);
        setD(newIssue());
      }}
      doneNote={(sent) => (
        <Notice tone="warn">
          {m.issue.backup}
          <span className="selectable mt-1 block font-mono text-[0.86em] break-all">{sent.package}</span>
        </Notice>
      )}
      formSteps={[{ label: m.issue.fill, ready: true, check, body: form, aside: reset }]}
    />
  );
}
