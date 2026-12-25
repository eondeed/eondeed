// 各种交易的表单：登记、发送、转让、核销。签发内容多，单独占一页，见 pages/Issue.tsx。
// 后半段的摘要、签名、结果是共用的。
import { isHash } from "@eondeed/sdk";
import { useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useM } from "../i18n";
import { FormField, Money, Notice, RecipientInput } from "../kit";
import { useActive, useWallet } from "../store";
import { TxWizard } from "../txflow";
import type { WalletAsset } from "../types";

export function RegisterFlow({ onClose }: { onClose: () => void }) {
  const m = useM();
  const me = useActive();
  return (
    <TxWizard
      title={m.register.title}
      request={() => ({ kind: "register", from: me.name })}
      onClose={onClose}
      summaryNote={<Notice>{m.register.note}</Notice>}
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
                  className="input num heading h-16 pr-20 text-[1.75rem]"
                />
                <span className="pointer-events-none absolute top-1/2 right-5 -translate-y-1/2 text-fg-2">RWC</span>
              </div>
            </FormField>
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
      warning={m.redeem.note}
    />
  );
}
