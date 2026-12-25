import { retentionLabel, statusLabel } from "@eondeed/sdk";
import { Segmented, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { FilePlus2 } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { useM } from "../i18n";
import { Empty, Failed, ListFilter, ListSkeleton, Notice, PageHead, useNames, Who } from "../kit";
import { useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

type Tab = "held" | "issued";

export function AssetsPage() {
  const m = useM();
  const me = useActive();
  const { t } = useWallet();
  const { openDrawer } = useOverlay();
  const [tab, setTab] = useState<Tab>("held");
  const [search, setSearch] = useState("");
  const name = useNames();
  const q = useQuery({ queryKey: ["assets", me.address], queryFn: () => t.call("asset.list", { account: me.address }) });
  // 有效的排前面，已核销的放最后。
  const term = search.trim().toLowerCase();
  const id = term.replace(/\s/g, "");
  const list = (q.data?.[tab] ?? []).filter((a) => {
    const other = tab === "held" ? a.issuer : a.holder;
    return !term || a.id.includes(id) || other.includes(id) || name(other)?.label.toLowerCase().includes(term);
  }).sort((a, b) => Number(a.status !== "active") - Number(b.status !== "active"));

  return (
    <>
      <PageHead title={m.assets.title}>
        <Segmented
          label={m.assets.scope}
          value={tab}
          onChange={setTab}
          options={(["held", "issued"] as const).map((v) => ({ value: v, label: q.data ? `${m.assets[v]} ${q.data[v].length}` : m.assets[v] }))}
        />
        <Link to="/issue" className="btn btn-primary">
          <FilePlus2 size={18} />
          {m.assets.issue}
        </Link>
      </PageHead>
      <section className="section">
        {(search || !!q.data?.[tab].length) && <ListFilter label={m.assets.search} value={search} onChange={setSearch} />}
        {q.data?.truncated && (
          <div className="mb-6">
            <Notice tone="warn">{m.assets.truncated}</Notice>
          </div>
        )}
        {q.isError ? (
          <Failed title={m.assets.loadError} error={q.error} onRetry={() => void q.refetch()} />
        ) : !q.data ? (
          <ListSkeleton />
        ) : list.length === 0 ? (
          <Empty title={term ? m.common.noMatches : tab === "held" ? m.assets.noHeld : m.assets.noIssued} />
        ) : (
          <div className="list-wrap">
            <table className="list">
              <caption className="sr-only">{m.assets[tab]}</caption>
              <thead>
                <tr>
                  <th scope="col">{m.assets.id}</th>
                  <th scope="col">{m.assets.retention}</th>
                  <th scope="col">{m.assets.tier}</th>
                  <th scope="col">{tab === "held" ? m.assets.issuer : m.assets.holder}</th>
                  <th scope="col">{m.assets.status}</th>
                </tr>
              </thead>
              <tbody>
                {list.map((a) => (
                  <tr key={a.id} onClick={() => openDrawer({ kind: "asset", id: a.id })}>
                    <td>
                      <button type="button" className="link font-mono text-[0.92em]">
                        {a.id.slice(0, 8)}…{a.id.slice(-6)}
                      </button>
                    </td>
                    <td className="whitespace-nowrap">
                      <span className="font-semibold">{retentionLabel(a.retention_days)}</span>
                      {a.retention_days % 365 === 0 && <span className="num minor ml-2 text-fg-2">{m.common.days(a.retention_days)}</span>}
                    </td>
                    <td>
                      <TierBadge tier={a.tier} />
                    </td>
                    <td>
                      <Who address={tab === "held" ? a.issuer : a.holder} brief className="max-w-[max(13rem,26cqi)]" />
                    </td>
                    <td>
                      <StatusPill tone={a.status === "redeemed" ? "off" : "ok"}>{statusLabel(a.status)}</StatusPill>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}
