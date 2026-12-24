import { isHash, timeAgo } from "@eondeed/sdk";
import { CopyButton, EmptyState, Identicon, Skeleton } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, BadgeCheck, Pencil, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { errorText, FormField, Modal, Notice } from "../kit";
import { useOverlay } from "../overlay";
import { useWallet } from "../store";
import type { Contact } from "../types";

export function BookPage() {
  const { t, toast } = useWallet();
  const qc = useQueryClient();
  const { openModal } = useOverlay();
  const book = useQuery({ queryKey: ["book"], queryFn: () => t.call("book.list") });
  const [removing, setRemoving] = useState<Contact | null>(null);

  async function remove(c: Contact) {
    try {
      await t.call("book.remove", { address: c.address });
      await qc.invalidateQueries({ queryKey: ["book"] });
      toast("info", `已从地址簿删掉“${c.label}”。`);
    } catch (e) {
      toast("bad", errorText(e));
    }
    setRemoving(null);
  }

  return (
    <div className="grid gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="max-w-xl text-fg-2">给常用的地址起个名字。地址簿只存在这台电脑上；“已核验”表示你通过另一个渠道核对过这个地址。</p>
        <button type="button" className="btn btn-primary" onClick={() => openModal({ kind: "contact" })}>
          <Plus size={16} />
          添加地址
        </button>
      </div>
      <div className="overflow-hidden rounded-panel border border-line bg-surface shadow-panel">
        {!book.data ? (
          <div className="p-5">
            <Skeleton className="h-24" />
          </div>
        ) : book.data.length === 0 ? (
          <EmptyState title="地址簿是空的" hint="添加之后，发送和转让时可以直接挑选，不用每次粘贴 96 位地址。" />
        ) : (
          <ul className="divide-y divide-line">
            {book.data.map((c) => (
              <li key={c.address} className="flex items-center gap-3.5 px-5 py-3">
                <Identicon value={c.address} size={28} />
                <div className="min-w-0 flex-1">
                  <p className="flex items-center gap-2">
                    <span className="truncate font-medium">{c.label}</span>
                    {c.verified ? (
                      <span className="inline-flex shrink-0 items-center gap-1 text-sm text-fg-2">
                        <BadgeCheck size={14} className="text-ok" />
                        已核验
                      </span>
                    ) : (
                      <span className="shrink-0 text-sm text-warn">未核验</span>
                    )}
                  </p>
                  <p className="mt-0.5 flex items-center gap-1 text-sm text-fg-3">
                    <span className="font-mono text-[0.8rem]">
                      {c.address.slice(0, 12)}…{c.address.slice(-10)}
                    </span>
                    <CopyButton value={c.address} label="复制地址" />
                    {c.note && <span className="ml-2 truncate">{c.note}</span>}
                  </p>
                </div>
                <span className="hidden shrink-0 text-sm text-fg-3 lg:block">{timeAgo(c.updated_ms)}改过</span>
                <div className="flex shrink-0 gap-1">
                  <IconButton label={`发送给 ${c.label}`} onClick={() => openModal({ kind: "send", to: c.address })}>
                    <ArrowUpRight size={16} />
                  </IconButton>
                  <IconButton label={`修改 ${c.label}`} onClick={() => openModal({ kind: "contact", contact: c })}>
                    <Pencil size={15} />
                  </IconButton>
                  <IconButton label={`删掉 ${c.label}`} onClick={() => setRemoving(c)}>
                    <Trash2 size={15} />
                  </IconButton>
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>
      {removing && (
        <Modal
          title="删掉这个地址"
          onClose={() => setRemoving(null)}
          footer={
            <>
              <button type="button" className="btn" onClick={() => setRemoving(null)}>
                保留
              </button>
              <button type="button" className="btn btn-danger" data-autofocus onClick={() => void remove(removing)}>
                删掉
              </button>
            </>
          }
        >
          <p>
            从地址簿删掉“{removing.label}”。只删这台电脑上的名字，链上的账户不受影响。
          </p>
        </Modal>
      )}
    </div>
  );
}

function IconButton({ label, onClick, children }: { label: string; onClick: () => void; children: ReactNode }) {
  return (
    <button type="button" aria-label={label} title={label} onClick={onClick} className="grid size-8 place-items-center rounded-control text-fg-2 hover:bg-line hover:text-fg">
      {children}
    </button>
  );
}

/** 添加或修改一个地址。 */
export function ContactModal({ contact, address: initial, onClose }: { contact?: Contact; address?: string; onClose: () => void }) {
  const { t, accounts } = useWallet();
  const qc = useQueryClient();
  const [address, setAddress] = useState(contact?.address ?? initial ?? "");
  const [label, setLabel] = useState(contact?.label ?? "");
  const [verified, setVerified] = useState(contact?.verified ?? false);
  const [note, setNote] = useState(contact?.note ?? "");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const addr = address.trim().toLowerCase();
  const own = accounts.find((a) => a.address === addr);

  async function save() {
    setBusy(true);
    setError("");
    try {
      await t.call("book.put", { address: addr, label: label.trim(), verified, note: note.trim() || undefined });
      await qc.invalidateQueries({ queryKey: ["book"] });
      onClose();
    } catch (e) {
      setError(errorText(e));
      setBusy(false);
    }
  }

  return (
    <Modal
      title={contact ? "修改地址" : "添加地址"}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            取消
          </button>
          <button type="button" className="btn btn-primary" disabled={!isHash(addr) || !label.trim() || !!own || busy} onClick={() => void save()}>
            保存
          </button>
        </>
      }
    >
      <div className="grid gap-4">
        <FormField label="地址" error={addr && !isHash(addr) ? "地址是 96 位十六进制" : own ? `这是本机账户 ${own.name} 的地址，不用加进地址簿` : undefined}>
          <textarea
            value={address}
            onChange={(e) => setAddress(e.target.value.replace(/\s+/g, ""))}
            readOnly={!!contact}
            rows={2}
            spellCheck={false}
            aria-invalid={!!addr && !isHash(addr)}
            placeholder="96 位十六进制地址"
            className="input resize-none font-mono text-[0.84rem] break-all read-only:text-fg-2"
          />
        </FormField>
        <FormField label="名字" hint="最长 40 个字。">
          <input value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} placeholder="例如 浦发银行 质押部" className="input" />
        </FormField>
        <FormField label="备注（可不填）">
          <input value={note} onChange={(e) => setNote(e.target.value)} maxLength={120} placeholder="地址是从哪里来的" className="input" />
        </FormField>
        <label className="flex items-start gap-2.5 text-sm">
          <input type="checkbox" checked={verified} onChange={(e) => setVerified(e.target.checked)} className="mt-1 size-4 accent-[var(--text)]" />
          <span>
            已核验：我通过另一个渠道（当面、电话、合同）核对过这个地址。
            <span className="mt-0.5 block text-fg-3">没核验的地址，发送和转让时会提醒。</span>
          </span>
        </label>
        {error && <Notice tone="bad">{error}</Notice>}
      </div>
    </Modal>
  );
}
