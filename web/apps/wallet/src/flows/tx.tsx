// 各种交易的表单：登记、发送、签发、转让、核销。后半段的摘要、签名、结果是共用的。
import { formatBytes, formatInt, isHash, retentionLabel, sigAlg } from "@eondeed/sdk";
import { cx, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { FormField, Money, Notice, RecipientInput } from "../kit";
import { useActive, useWallet } from "../store";
import { TxWizard } from "../txflow";
import type { WalletAsset } from "../types";

const ML = "ML-DSA-44";
const SLH = "SLH-DSA-SHA2-128s";

export function RegisterFlow({ onClose }: { onClose: () => void }) {
  const me = useActive();
  return (
    <TxWizard
      title="登记公钥"
      request={() => ({ kind: "register", from: me.name })}
      onClose={onClose}
      summaryNote={
        <Notice>
          登记把这个账户的三把公钥写到链上，之后才能发交易、接收仓单的资料授权。登记交易带两种签名，证明两把签名私钥都在你手里。只需要做一次。
        </Notice>
      }
    />
  );
}

export function SendFlow({ onClose, to: initialTo = "" }: { onClose: () => void; to?: string }) {
  const me = useActive();
  const { t } = useWallet();
  const [to, setTo] = useState(initialTo);
  const [amount, setAmount] = useState("");
  const acct = useQuery({ queryKey: ["account", me.address], queryFn: () => t.call("account.get", { account: me.address }) });
  const amountOk = /^\d+(\.\d{1,6})?$/.test(amount) && Number(amount) > 0;
  return (
    <TxWizard
      title="发送"
      onClose={onClose}
      request={() => ({ kind: "pay", from: me.name, to, amount: `${amount}rwc` })}
      formSteps={[
        {
          label: "收款方",
          ready: isHash(to) && to !== me.address,
          body: <RecipientInput label="发给谁" value={to} onChange={setTo} exclude={me.address} />,
        },
        {
          label: "金额",
          ready: amountOk,
          body: (
            <FormField
              label="金额"
              error={amount && !amountOk ? "写一个大于 0 的数，小数最多 6 位" : undefined}
              hint={
                <>
                  可用余额 <Money value={acct.data?.balance} />。手续费另算，下一步会列出来。
                </>
              }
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

const DOC_TEMPLATE: DocRow[] = [
  { key: "品名", value: "" },
  { key: "数量", value: "" },
  { key: "单位", value: "吨" },
  { key: "仓库", value: "" },
  { key: "垛位", value: "" },
];

export function IssueFlow({ onClose }: { onClose: () => void }) {
  const me = useActive();
  const { t, info } = useWallet();
  const chain = useQuery({ queryKey: ["chain"], queryFn: () => t.call("chain.status") });
  const [holder, setHolder] = useState("");
  const [days, setDays] = useState("365");
  const [rows, setRows] = useState<DocRow[]>(DOC_TEMPLATE);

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
      title="签发仓单"
      onClose={onClose}
      request={() => ({ kind: "issue", from: me.name, to: holder, days: d, doc })}
      doneNote={(sent) => (
        <Notice tone="warn">
          资料没有上链，只在这台电脑的资料包里：
          <span className="selectable mt-1 block font-mono text-[0.8rem] break-all">{sent.package}</span>
          资料包丢了，就再也证明不了仓单的内容。请把它备份到别处。
        </Notice>
      )}
      formSteps={[
        {
          label: "持有人",
          ready: isHash(holder),
          body: (
            <div className="grid gap-3">
              <RecipientInput label="仓单签给谁" value={holder} onChange={setHolder} />
              <button type="button" className="link w-fit text-sm" onClick={() => setHolder(me.address)}>
                签给当前账户自己
              </button>
            </div>
          ),
        },
        {
          label: "存证期限",
          ready: daysOk,
          body: (
            <div className="grid gap-4">
              <FormField label="这张仓单的记录要保存多少天" error={days && !daysOk ? `填 1 到 ${formatInt(info.max_retention_days)} 之间的整数` : undefined}>
                <div className="flex flex-wrap items-center gap-2">
                  <input
                    value={days}
                    onChange={(e) => setDays(e.target.value.trim())}
                    inputMode="numeric"
                    aria-invalid={!!days && !daysOk}
                    className="input num w-32 text-lg"
                  />
                  <span className="text-fg-2">天{daysOk && `，约 ${retentionLabel(d)}`}</span>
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
                    { tier: "single", on: daysOk && !dual, when: threshold > 1 ? `不满 ${formatInt(threshold)} 天` : "所有期限", bytes: single, algs: "ML-DSA-44" },
                    { tier: "dual", on: daysOk && dual, when: threshold > 0 ? `满 ${formatInt(threshold)} 天` : "这条链不要求", bytes: both, algs: "ML-DSA-44 加 SLH-DSA" },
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
                      {o.on && <span className="text-xs text-fg-2">这张仓单</span>}
                    </div>
                    <p className="mt-2 text-sm text-fg-2">{o.when}</p>
                    <p className="mt-0.5 text-sm">{o.algs}</p>
                    <p className="num mt-0.5 text-sm text-fg-3">每笔交易的签名 {formatBytes(o.bytes)}</p>
                  </div>
                ))}
              </div>
              <p className="text-sm text-fg-3">
                签名等级在签发时定下，之后每次转让和核销都按它来。双签的交易更长，手续费按字节算，所以也更贵。
              </p>
            </div>
          ),
        },
        {
          label: "资料",
          ready: filled.length > 0 && !dupKey,
          body: (
            <div className="grid gap-3">
              <p className="text-sm text-fg-2">
                资料不上链。链上只写它的哈希承诺；资料加密成资料包留在本机，只有发行人和持有人能解开。
              </p>
              <ul className="grid gap-2">
                {rows.map((r, i) => (
                  <li key={i} className="grid grid-cols-[9rem_1fr_auto] gap-2">
                    <input value={r.key} onChange={(e) => setRow(i, { key: e.target.value })} placeholder="项目" aria-label={`第 ${i + 1} 项的名称`} className="input" />
                    <input value={r.value} onChange={(e) => setRow(i, { value: e.target.value })} placeholder="内容" aria-label={`第 ${i + 1} 项的内容`} className="input" />
                    <button
                      type="button"
                      onClick={() => setRows(rows.filter((_, j) => j !== i))}
                      aria-label={`删掉第 ${i + 1} 项`}
                      className="grid size-10 place-items-center rounded-control text-fg-3 hover:bg-line hover:text-fg"
                    >
                      <Trash2 size={15} />
                    </button>
                  </li>
                ))}
              </ul>
              <button type="button" className="btn btn-sm w-fit" onClick={() => setRows([...rows, { key: "", value: "" }])}>
                <Plus size={14} />
                加一项
              </button>
              {dupKey && <Notice tone="bad">“{dupKey}”出现了两次，项目名称不能重复。</Notice>}
            </div>
          ),
        },
      ]}
    />
  );
}

export function TransferFlow({ asset, onClose }: { asset: WalletAsset; onClose: () => void }) {
  const me = useActive();
  const { settings } = useWallet();
  const [to, setTo] = useState("");
  return (
    <TxWizard
      title="转让仓单"
      onClose={onClose}
      request={() => ({ kind: "transfer", from: me.name, asset_id: asset.id, to, omit_slhdsa: settings.omit_slhdsa })}
      summaryNote={<Notice>仓单不可拆分，转让的是整张。转让之后只有受让人能再转让或核销。</Notice>}
      doneNote={() => (
        <Notice>受让人要查看仓单资料，还需要你把资料包追加授权给他，并把资料包文件发过去。在仓单详情里可以操作。</Notice>
      )}
      formSteps={[
        {
          label: "受让人",
          ready: isHash(to) && to !== me.address,
          body: <RecipientInput label="转让给谁" value={to} onChange={setTo} exclude={me.address} />,
        },
      ]}
    />
  );
}

export function RedeemFlow({ asset, onClose }: { asset: WalletAsset; onClose: () => void }) {
  const me = useActive();
  const { settings } = useWallet();
  return (
    <TxWizard
      title="核销仓单"
      onClose={onClose}
      request={() => ({ kind: "redeem", from: me.name, asset_id: asset.id, omit_slhdsa: settings.omit_slhdsa })}
      summaryNote={<Notice tone="warn">核销表示货已提走。核销之后这张仓单不能再转让，也不能撤销。链上的记录会一直保留。</Notice>}
    />
  );
}
