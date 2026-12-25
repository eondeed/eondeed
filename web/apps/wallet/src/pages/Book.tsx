import { isHash, timeAgo } from "@eondeed/sdk";
import { CopyButton, EmptyState, Identicon, Skeleton } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, BadgeCheck, Pencil, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useM } from "../i18n";
import { errorText, FormField, Modal, Notice, PageHead } from "../kit";
import { useOverlay } from "../overlay";
import { useWallet } from "../store";
import type { Contact } from "../types";

export function BookPage() {
  const m = useM();
  const { t, toast } = useWallet();
  const qc = useQueryClient();
  const { openModal } = useOverlay();
  const book = useQuery({ queryKey: ["book"], queryFn: () => t.call("book.list") });
  const [removing, setRemoving] = useState<Contact | null>(null);

  async function remove(c: Contact) {
    try {
      await t.call("book.remove", { address: c.address });
      await qc.invalidateQueries({ queryKey: ["book"] });
      toast("info", m.book.removed(c.label));
    } catch (e) {
      toast("bad", errorText(e));
    }
    setRemoving(null);
  }

  return (
    <>
      <PageHead title={m.book.title}>
        <button type="button" className="btn btn-primary" onClick={() => openModal({ kind: "contact" })}>
          <Plus size={16} />
          {m.book.add}
        </button>
      </PageHead>
      <div className="card overflow-hidden">
        {!book.data ? (
          <div className="p-5">
            <Skeleton className="h-24" />
          </div>
        ) : book.data.length === 0 ? (
          <EmptyState title={m.book.empty} />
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
                        {m.common.verified}
                      </span>
                    ) : (
                      <span className="shrink-0 text-sm text-warn">{m.common.unverified}</span>
                    )}
                  </p>
                  <p className="mt-0.5 flex items-center gap-1 text-sm text-fg-3">
                    <span className="font-mono text-[0.8rem]">
                      {c.address.slice(0, 12)}…{c.address.slice(-10)}
                    </span>
                    <CopyButton value={c.address} label={m.common.copyAddress} />
                    {c.note && <span className="ml-2 truncate">{c.note}</span>}
                  </p>
                </div>
                <span className="hidden shrink-0 text-sm text-fg-3 lg:block">{m.book.edited(timeAgo(c.updated_ms))}</span>
                <div className="flex shrink-0 gap-1">
                  <IconButton label={m.book.sendTo(c.label)} onClick={() => openModal({ kind: "send", to: c.address })}>
                    <ArrowUpRight size={16} />
                  </IconButton>
                  <IconButton label={m.book.editOne(c.label)} onClick={() => openModal({ kind: "contact", contact: c })}>
                    <Pencil size={15} />
                  </IconButton>
                  <IconButton label={m.book.removeOne(c.label)} onClick={() => setRemoving(c)}>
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
          title={m.book.removeTitle}
          onClose={() => setRemoving(null)}
          footer={
            <>
              <button type="button" className="btn" data-autofocus onClick={() => setRemoving(null)}>
                {m.common.cancel}
              </button>
              <button type="button" className="btn btn-danger" onClick={() => void remove(removing)}>
                {m.book.remove}
              </button>
            </>
          }
        >
          <p>{m.book.removeText(removing.label)}</p>
        </Modal>
      )}
    </>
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
  const m = useM();
  const { t, accounts } = useWallet();
  const qc = useQueryClient();
  const [address, setAddress] = useState(contact?.address ?? initial ?? "");
  const [label, setLabel] = useState(contact?.label ?? "");
  const [verified, setVerified] = useState(contact?.verified ?? false);
  const [note, setNote] = useState(contact?.note ?? "");
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);
  const addr = address.trim().toLowerCase();
  const own = accounts.find((a) => a.address === addr);

  async function save() {
    setBusy(true);
    setError(null);
    try {
      await t.call("book.put", { address: addr, label: label.trim(), verified, note: note.trim() || undefined });
      await qc.invalidateQueries({ queryKey: ["book"] });
      onClose();
    } catch (e) {
      setError(e);
      setBusy(false);
    }
  }

  return (
    <Modal
      title={contact ? m.book.edit : m.book.add}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" onClick={onClose}>
            {m.common.cancel}
          </button>
          <button type="button" className="btn btn-primary" disabled={!isHash(addr) || !label.trim() || !!own || busy} onClick={() => void save()}>
            {m.common.save}
          </button>
        </>
      }
    >
      <div className="grid gap-4">
        <FormField label={m.book.address} error={addr && !isHash(addr) ? m.common.addressFormat : own ? m.book.ownAddress(own.name) : undefined}>
          <textarea
            value={address}
            onChange={(e) => setAddress(e.target.value.replace(/\s+/g, ""))}
            readOnly={!!contact}
            rows={2}
            spellCheck={false}
            aria-invalid={!!addr && !isHash(addr)}
            placeholder={m.common.addressPlaceholder}
            className="input resize-none font-mono text-[0.84rem] break-all read-only:text-fg-2"
          />
        </FormField>
        <FormField label={m.book.label}>
          <input value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} placeholder={m.book.labelPlaceholder} className="input" />
        </FormField>
        <FormField label={m.book.note}>
          <input value={note} onChange={(e) => setNote(e.target.value)} maxLength={120} placeholder={m.book.notePlaceholder} className="input" />
        </FormField>
        <label className="flex items-start gap-2.5 text-sm">
          <input type="checkbox" checked={verified} onChange={(e) => setVerified(e.target.checked)} className="mt-0.5 size-4 shrink-0 accent-[var(--text)]" />
          <span>{m.book.verified}</span>
        </label>
        {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
      </div>
    </Modal>
  );
}
