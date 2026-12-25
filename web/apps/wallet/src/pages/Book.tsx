import { isHash, timeAgo } from "@eondeed/sdk";
import { CopyButton, Identicon } from "@eondeed/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, BadgeCheck, Pencil, Plus, Trash2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useM } from "../i18n";
import { Empty, errorText, Failed, FormField, ListFilter, ListSkeleton, Modal, Notice, PageHead } from "../kit";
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
  const [busy, setBusy] = useState(false);
  const [search, setSearch] = useState("");
  const term = search.trim().toLowerCase();
  const contacts = book.data?.filter((c) =>
    !term || c.label.toLowerCase().includes(term) || c.address.includes(term.replace(/\s/g, "")) || c.note?.toLowerCase().includes(term),
  );

  async function remove(c: Contact) {
    if (busy) return;
    setBusy(true);
    try {
      await t.call("book.remove", { address: c.address });
      await qc.invalidateQueries({ queryKey: ["book"] });
      toast("info", m.book.removed(c.label));
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setBusy(false);
    }
    setRemoving(null);
  }

  return (
    <>
      <PageHead title={m.book.title}>
        <button type="button" className="btn btn-primary" onClick={() => openModal({ kind: "contact" })}>
          <Plus size={18} />
          {m.book.add}
        </button>
      </PageHead>
      <section className="section">
        {!!book.data?.length && <ListFilter label={m.book.search} value={search} onChange={setSearch} />}
        {book.isError ? (
          <Failed title={m.book.loadError} error={book.error} onRetry={() => void book.refetch()} />
        ) : !contacts ? (
          <ListSkeleton />
        ) : contacts.length === 0 ? (
          <Empty title={book.data?.length ? m.common.noMatches : m.book.empty} />
        ) : (
          <div className="list-wrap">
            <table className="list">
              <caption className="sr-only">{m.book.title}</caption>
              <thead>
                <tr>
                  <th scope="col">{m.book.label}</th>
                  <th scope="col">{m.book.address}</th>
                  <th scope="col">{m.book.check}</th>
                  <th scope="col" className="minor">
                    {m.book.changed}
                  </th>
                  <td />
                </tr>
              </thead>
              <tbody>
                {contacts.map((c) => (
                  <tr key={c.address}>
                    <td>
                      <span className="inline-flex max-w-72 items-center gap-3">
                        <Identicon value={c.address} size={28} />
                        <span className="min-w-0">
                          <span className="block truncate font-semibold">{c.label}</span>
                          {c.note && (
                            <span className="block truncate text-fg-2" title={c.note}>
                              {c.note}
                            </span>
                          )}
                        </span>
                      </span>
                    </td>
                    <td>
                      <span className="inline-flex items-center gap-1 whitespace-nowrap">
                        <span className="font-mono text-[0.86em]" title={c.address}>
                          {c.address.slice(0, 8)}…{c.address.slice(-6)}
                        </span>
                        <CopyButton value={c.address} label={m.common.copyAddress} />
                      </span>
                    </td>
                    <td className="whitespace-nowrap">
                      {c.verified ? (
                        <span className="inline-flex items-center gap-1.5">
                          <BadgeCheck size={16} className="text-ok" />
                          {m.common.verified}
                        </span>
                      ) : (
                        <span className="text-warn">{m.common.unverified}</span>
                      )}
                    </td>
                    <td className="minor whitespace-nowrap text-fg-2">{timeAgo(c.updated_ms)}</td>
                    <td>
                      <span className="inline-flex gap-2">
                        <IconButton label={m.book.sendTo(c.label)} onClick={() => openModal({ kind: "send", to: c.address })}>
                          <ArrowUpRight size={18} />
                        </IconButton>
                        <IconButton label={m.book.editOne(c.label)} onClick={() => openModal({ kind: "contact", contact: c })}>
                          <Pencil size={16} />
                        </IconButton>
                        <IconButton label={m.book.removeOne(c.label)} onClick={() => setRemoving(c)}>
                          <Trash2 size={16} />
                        </IconButton>
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      {removing && (
        <Modal
          title={m.book.removeTitle}
          locked={busy}
          onClose={() => setRemoving(null)}
          footer={
            <>
              <button type="button" className="btn" data-autofocus disabled={busy} onClick={() => setRemoving(null)}>
                {m.common.cancel}
              </button>
              <button type="button" className="btn btn-danger" disabled={busy} onClick={() => void remove(removing)}>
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
    <button type="button" aria-label={label} title={label} onClick={onClick} className="icon-btn">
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
      locked={busy}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn" disabled={busy} onClick={onClose}>
            {m.common.cancel}
          </button>
          <button type="button" className="btn btn-primary" disabled={!isHash(addr) || !label.trim() || !!own || busy} onClick={() => void save()}>
            {m.common.save}
          </button>
        </>
      }
    >
      <div className="grid gap-5" inert={busy}>
        <FormField label={m.book.address} error={addr && !isHash(addr) ? m.common.addressFormat : own ? m.book.ownAddress(own.name) : undefined}>
          <textarea
            value={address}
            onChange={(e) => setAddress(e.target.value.replace(/\s+/g, ""))}
            readOnly={!!contact}
            rows={2}
            spellCheck={false}
            aria-invalid={!!addr && !isHash(addr)}
            placeholder={m.common.addressPlaceholder}
            className="input resize-none font-mono text-[0.86em] break-all read-only:text-fg-2"
          />
        </FormField>
        <FormField label={m.book.label}>
          <input value={label} onChange={(e) => setLabel(e.target.value)} maxLength={40} placeholder={m.book.labelPlaceholder} className="input" />
        </FormField>
        <FormField label={m.book.note}>
          <input value={note} onChange={(e) => setNote(e.target.value)} maxLength={120} placeholder={m.book.notePlaceholder} className="input" />
        </FormField>
        <label className="flex items-start gap-3">
          <input type="checkbox" checked={verified} onChange={(e) => setVerified(e.target.checked)} className="mt-[0.3em] size-4 shrink-0 accent-[var(--text)]" />
          <span>{m.book.verified}</span>
        </label>
        {error !== null && <Notice tone="bad">{errorText(error)}</Notice>}
      </div>
    </Modal>
  );
}
