// 仓单详情抽屉：链上记录、流转路线，以及能对它做的事。
import { retentionLabel, statusLabel, type AssetStep } from "@eondeed/sdk";
import { ErrorState, Field, Fields, HashText, RouteLine, SigAlgList, Skeleton, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { useState } from "react";
import { useM } from "../i18n";
import { Drawer, errorText, Notice, useNames, Who } from "../kit";
import { useExplorer, useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

export function AssetDrawer({ id, onClose }: { id: string; onClose: () => void }) {
  const m = useM();
  const me = useActive();
  const { t, toast } = useWallet();
  const { openModal } = useOverlay();
  const explore = useExplorer();
  const names = useNames();
  const [exporting, setExporting] = useState(false);
  const asset = useQuery({ queryKey: ["asset", id], queryFn: () => t.call("asset.get", { id }) });
  const history = useQuery({ queryKey: ["history", id], queryFn: () => t.call("asset.history", { id }) });
  const a = asset.data;
  const mine = a?.holder === me.address && a.status === "active";
  const steps: AssetStep[] = (history.data ?? []).map((s) => ({ ...s, from: s.sender, fee: "0" }));

  async function exportProof() {
    const out = await t.pickSavePath(m.asset.proofFile(id.slice(0, 8)));
    if (!out) return;
    setExporting(true);
    try {
      const p = await t.call("proof.get", { asset_id: id, out });
      toast("ok", m.asset.proofSaved(p.file ?? out, p.height));
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setExporting(false);
    }
  }

  return (
    <Drawer title={m.asset.title} onClose={onClose} wide>
      {asset.isError ? (
        <ErrorState title={m.asset.loadError} detail={errorText(asset.error)} onRetry={() => void asset.refetch()} />
      ) : !a ? (
        <div className="grid gap-3 p-6">
          <Skeleton className="h-6 w-48" />
          <Skeleton className="h-40" />
        </div>
      ) : (
        <>
          <div className="grid gap-4 p-6">
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <TierBadge tier={a.tier} />
              <StatusPill tone={a.status === "active" ? "ok" : "off"}>{statusLabel(a.status)}</StatusPill>
              <span className="num text-sm text-fg-2">{m.asset.retention(a.retention_days, retentionLabel(a.retention_days))}</span>
            </div>
            <div className="flex flex-wrap gap-2">
              {mine && (
                <>
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => openModal({ kind: "transfer", asset: a })}>
                    {m.asset.transfer}
                  </button>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "redeem", asset: a })}>
                    {m.asset.redeem}
                  </button>
                </>
              )}
              {a.package && (
                <>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "verify", assetId: a.id })}>
                    {m.asset.verify}
                  </button>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "grant", assetId: a.id })}>
                    {m.asset.grant}
                  </button>
                </>
              )}
              <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "audit", assetId: a.id })}>
                {m.asset.audit}
              </button>
              <button type="button" className="btn btn-sm" disabled={exporting} onClick={() => void exportProof()}>
                {m.asset.exportProof}
              </button>
            </div>
            {a.status === "active" && !mine && a.holder !== me.address && (
              <p className="text-sm text-fg-3">{m.asset.notHolder}</p>
            )}
          </div>

          <section className="border-t border-line px-6 py-5">
            <h3 className="mb-4 font-medium">{m.asset.route}</h3>
            {history.isError ? (
              <Notice tone="bad">{errorText(history.error)}</Notice>
            ) : history.data ? (
              <RouteLine issuer={a.issuer} steps={steps} status={a.status} addressHref={(x) => `/address/${x}`} txHref={(x) => `/tx/${x}`} addressLabel={(x) => names(x)?.label} />
            ) : (
              <Skeleton className="h-32" />
            )}
          </section>

          <Fields className="border-y border-line">
            <Field label={m.asset.id}>
              <HashText value={a.id} full className="text-fg" />
            </Field>
            <Field label={m.asset.requiredSigs}>
              <SigAlgList algs={a.required_sigs} />
            </Field>
            <Field label={m.asset.issuer}>
              <Who address={a.issuer} />
            </Field>
            <Field label={m.asset.holder}>
              <Who address={a.holder} />
            </Field>
            <Field label={m.asset.commitment} hint={m.asset.commitmentHint}>
              <HashText value={a.commitment} head={14} tail={10} />
            </Field>
            <Field label={m.asset.version} hint={m.asset.versionHint}>
              <span className="num">{a.version}</span>
            </Field>
            <Field label={m.asset.package}>
              {a.package ? (
                <>
                  <span className="selectable block font-mono text-[0.8rem] break-all">{a.package}</span>
                  {a.recipients && <span className="mt-1 block text-sm text-fg-3">{m.asset.packageOpeners(a.recipients.length)}</span>}
                </>
              ) : (
                <span className="text-fg-2">{m.asset.noPackage}</span>
              )}
            </Field>
          </Fields>
          <div className="p-6">
            <button type="button" className="btn" onClick={() => explore(`/asset/${a.id}`)}>
              <ExternalLink size={15} />
              {m.common.viewInExplorer}
            </button>
          </div>
        </>
      )}
    </Drawer>
  );
}
