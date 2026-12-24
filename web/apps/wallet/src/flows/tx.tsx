// 各种交易的表单：登记、发送、签发、转让、核销。后半段的摘要、签名、结果是共用的。
import { isHash, retentionLabel, sigAlg } from "@eondeed/sdk";
import { cx, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Check, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { currentMessages, useM } from "../i18n";
import { FormField, Money, Notice, RecipientInput } from "../kit";
import { useActive, useWallet } from "../store";
import { TxWizard } from "../txflow";
import type { WalletAsset } from "../types";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

export function RegisterFlow({ onClose }: { onClose: () => void }) {
  const m = useM();
  const me = useActive();
  return (
    <TxWizard
      title={m.register.title}
      request={() => ({ kind: "register", from: me.name })}
      onClose={onClose}
      summaryNote={
        <Notice>{m.register.note}</Notice>
      }
    />
  );
}

export function SendFlow({ onClose, to: initialTo = "" }: { onClose: () => void; to?: string }) {
  const m = useM();
  const me = useActive();
  const { t } = useWallet();
  const [to, setTo] = useState(initialTo);
  const [amount, setAmount] = useState("");
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const amountOk = /^\d+(\.\d{1,6})?$/.test(amount) && Number(amount) > 0;
  return (
    <TxWizard
      title={m.send.title}
      onClose={onClose}
      request={() => ({ kind: "pay", from: me.name, to, amount: `${amount}rwc` })}
      formSteps={[
        {
          label: m.send.payee,
          ready: isHash(to) && to !== me.address,
          body: <RecipientInput label={m.send.to} value={to} onChange={setTo} exclude={me.address} />,
        },
        {
          label: m.send.amount,
          ready: amountOk,
          body: (
            <FormField
              label={m.send.amount}
              error={amount && !amountOk ? m.send.amountInvalid : undefined}
              hint={m.send.available(<Money value={acct.data?.balance} />)}
            >
              <div className="relative">
                <input
                  value={amount}
                  onChange={(e) => setAmount(e.target.value.trim())}
                  inputMode="decimal"
                  placeholder="0"
                  aria-invalid={!!amount && !amountOk}
                  className="input num h-14 pr-16 text-2xl"
                />
                <span className="pointer-events-none absolute top-1/2 right-4 -translate-y-1/2 text-fg-2">RWC</span>
              </div>
            </FormField>
          ),
        },
      ]}
    />
  );
}

const PRESETS = [90, 365, 1825, 3650, 7300];

interface DocRow {
  key: string;
  value: string;
}

/** 默认的几个项目，按打开表单时的语言写。第三项是单位，先填上常用的。 */
function docTemplate(): DocRow[] {
  const { template, unit } = currentMessages().issue;
  return template.map((key, i) => ({ key, value: i === 2 ? unit : "" }));
}

export function IssueFlow({ onClose }: { onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { t, info } = useWallet();
  const chain = useQuery({ queryKey: ["chain"], queryFn: () => t.call("chain.status") });
  const [holder, setHolder] = useState("");
  const [days, setDays] = useState("365");
  const [rows, setRows] = useState<DocRow[]>(docTemplate);

  const d = /^\d+$/.test(days) ? Number(days) : 0;
  const daysOk = d >= 1 && d <= info.max_retention_days;
  const threshold = chain.data?.params.dual_sig_min_days ?? 0;
  const dual = threshold > 0 && d >= threshold;
  const filled = rows.filter((r) => r.key.trim() && r.value.trim());
  const keys = filled.map((r) => r.key.trim());
  const dupKey = keys.find((k, i) => keys.indexOf(k) !== i);
  const doc = Object.fromEntries(filled.map((r) => [r.key.trim(), r.value.trim()]));
  const single = sigAlg(ML).sigBytes;
  const both = single + sigAlg(SLH).sigBytes;
  const setRow = (i: number, patch: Partial<DocRow>) => setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  return (
    <TxWizard
      title={m.issue.title}
      onClose={onClose}
      request={() => ({ kind: "issue", from: me.name, to: holder, days: d, doc })}
      doneNote={(sent) => (
        <Notice tone="warn">
          {m.issue.backup}
          <span className="selectable mt-1 block font-mono text-[0.8rem] break-all">{sent.package}</span>
        </Notice>
      )}
      formSteps={[
        {
          label: m.issue.holder,
          ready: isHash(holder),
          body: (
            <div className="grid gap-3">
              <RecipientInput label={m.issue.to} value={holder} onChange={setHolder} />
              <button type="button" className="link w-fit text-sm" onClick={() => setHolder(me.address)}>
                {m.issue.toSelf}
              </button>
            </div>
          ),
        },
        {
          label: m.issue.retention,
          ready: daysOk,
          body: (
            <div className="grid gap-4">
              <FormField label={m.issue.days} error={days && !daysOk ? m.issue.daysInvalid(info.max_retention_days) : undefined}>
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    value={days}
                    onChange={(e) => setDays(e.target.value.trim())}
                    inputMode="numeric"
                    aria-invalid={!!days && !daysOk}
                    className="input num w-32 text-lg"
                  />
                  <span className="text-fg-2">{m.issue.daysUnit}{daysOk && m.issue.aboutLabel(retentionLabel(d))}</span>
                </div>
              </FormField>
              <div className="flex flex-wrap gap-1.5">
                {PRESETS.map((p) => (
                  <button
                    key={p}
                    type="button"
                    onClick={() => setDays(String(p))}
                    aria-pressed={d === p}
                    className={cx("btn btn-sm", d === p && "border-fg-2 bg-line")}
                  >
                    {retentionLabel(p)}
                  </button>
                ))}
              </div>
              {/* 档位：期限一过阈值，就从单签变成双签。 */}
              <div className="grid grid-cols-2 gap-2.5" aria-live="polite">
                {(
                  [
                    { tier: "single", on: daysOk && !dual, when: threshold > 1 ? m.issue.below(threshold) : m.issue.always, bytes: single, algs: "ML-DSA-44" },
                    { tier: "dual", on: daysOk && dual, when: threshold > 0 ? m.issue.atLeast(threshold) : m.issue.never, bytes: both, algs: m.issue.dualAlgs },
                  ] as const
                ).map((o) => (
                  <div
                    key={o.tier}
                    className={cx(
                      "rounded-control border p-3 transition-colors",
                      o.on ? "border-fg-2 bg-raised" : "border-line bg-sunken opacity-55",
                    )}
                  >
                    <div className="flex items-center justify-between gap-2">
                      <TierBadge tier={o.tier} />
                      {o.on && <Check aria-hidden size={16} className="text-fg-2" />}
                    </div>
                    <p className="mt-2 text-sm text-fg-2">{o.when}</p>
                    <p className="mt-0.5 text-sm">{o.algs}</p>
                    <p className="num mt-0.5 text-sm text-fg-3">{m.issue.sigSize(o.bytes)}</p>
                  </div>
                ))}
              </div>
              <p className="text-sm text-fg-3">{m.issue.tierFixed}</p>
            </div>
          ),
        },
        {
          label: m.issue.doc,
          ready: filled.length > 0 && !dupKey,
          body: (
            <div className="grid gap-3">
              <p className="text-sm text-fg-2">{m.issue.docNote}</p>
              <ul className="grid gap-2">
                {rows.map((r, i) => (
                  <li key={i} className="grid grid-cols-[9rem_1fr_auto] gap-2">
                    <input value={r.key} onChange={(e) => setRow(i, { key: e.target.value })} placeholder={m.issue.key} aria-label={m.issue.keyOf(i + 1)} className="input" />
                    <input value={r.value} onChange={(e) => setRow(i, { value: e.target.value })} placeholder={m.issue.value} aria-label={m.issue.valueOf(i + 1)} className="input" />
                    <button
                      type="button"
                      onClick={() => setRows(rows.filter((_, j) => j !== i))}
                      aria-label={m.issue.removeRow(i + 1)}
                      className="grid size-10 place-items-center rounded-control text-fg-3 hover:bg-line hover:text-fg"
                    >
                      <Trash2 size={15} />
                    </button>
                  </li>
                ))}
              </ul>
              <button type="button" className="btn btn-sm w-fit" onClick={() => setRows([...rows, { key: "", value: "" }])}>
                <Plus size={14} />
                {m.issue.addRow}
              </button>
              {dupKey && <Notice tone="bad">{m.issue.dupKey(dupKey)}</Notice>}
            </div>
          ),
        },
      ]}
    />
  );
}

export function TransferFlow({ asset, onClose }: { asset: WalletAsset; onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { settings } = useWallet();
  const [to, setTo] = useState("");
  return (
    <TxWizard
      title={m.transfer.title}
      onClose={onClose}
      request={() => ({ kind: "transfer", from: me.name, asset_id: asset.id, to, omit_slhdsa: settings.omit_slhdsa })}
      summaryNote={<Notice>{m.transfer.note}</Notice>}
      doneNote={() => <Notice>{m.transfer.after}</Notice>}
      formSteps={[
        {
          label: m.transfer.transferee,
          ready: isHash(to) && to !== me.address,
          body: <RecipientInput label={m.transfer.to} value={to} onChange={setTo} exclude={me.address} />,
        },
      ]}
    />
  );
}

export function RedeemFlow({ asset, onClose }: { asset: WalletAsset; onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { settings } = useWallet();
  return (
    <TxWizard
      title={m.redeem.title}
      onClose={onClose}
      request={() => ({ kind: "redeem", from: me.name, asset_id: asset.id, omit_slhdsa: settings.omit_slhdsa })}
      summaryNote={<Notice tone="warn">{m.redeem.note}</Notice>}
    />
  );
}
