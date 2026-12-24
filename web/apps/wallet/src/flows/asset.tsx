// 仓单详情抽屉：链上记录、流转路线，以及能对它做的事。
import { formatInt, retentionLabel, STATUS_LABEL, type AssetStep } from "@eondeed/sdk";
import { ErrorState, Field, Fields, HashText, RouteLine, SigAlgList, Skeleton, StatusPill, TierBadge } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { useState } from "react";
import { Drawer, errorText, Notice, useNames, Who } from "../kit";
import { useExplorer, useOverlay } from "../overlay";
import { useActive, useWallet } from "../store";

export function AssetDrawer({ id, onClose }: { id: string; onClose: () => void }) {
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
    const out = await t.pickSavePath(`仓单证明-${id.slice(0, 8)}.json`);
    if (!out) return;
    setExporting(true);
    try {
      const p = await t.call("proof.get", { asset_id: id, out });
      toast("ok", `状态证明已保存到 ${p.file ?? out}（高度 ${formatInt(p.height)}）。`);
    } catch (e) {
      toast("bad", errorText(e));
    } finally {
      setExporting(false);
    }
  }

  return (
    <Drawer title="仓单" onClose={onClose} wide>
      {asset.isError ? (
        <ErrorState title="读不到这张仓单" detail={errorText(asset.error)} onRetry={() => void asset.refetch()} />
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
              <StatusPill tone={a.status === "active" ? "ok" : "off"}>{STATUS_LABEL[a.status]}</StatusPill>
              <span className="text-sm text-fg-2">
                存证 <span className="num text-fg">{formatInt(a.retention_days)}</span> 天，约 {retentionLabel(a.retention_days)}
              </span>
            </div>
            <div className="flex flex-wrap gap-2">
              {mine && (
                <>
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => openModal({ kind: "transfer", asset: a })}>
                    转让
                  </button>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "redeem", asset: a })}>
                    核销
                  </button>
                </>
              )}
              {a.package && (
                <>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "verify", assetId: a.id })}>
                    核验资料
                  </button>
                  <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "grant", assetId: a.id })}>
                    追加授权
                  </button>
                </>
              )}
              <button type="button" className="btn btn-sm" onClick={() => openModal({ kind: "audit", assetId: a.id })}>
                审计
              </button>
              <button type="button" className="btn btn-sm" disabled={exporting} onClick={() => void exportProof()}>
                导出证明
              </button>
            </div>
            {a.status === "active" && !mine && a.holder !== me.address && (
              <p className="text-sm text-fg-3">这张仓单现在不在当前账户名下，只有持有人能转让或核销。</p>
            )}
          </div>

          <section className="border-t border-line px-6 py-5">
            <h3 className="mb-4 font-medium">流转路线</h3>
            {history.isError ? (
              <Notice tone="bad">{errorText(history.error)}</Notice>
            ) : history.data ? (
              <RouteLine issuer={a.issuer} steps={steps} status={a.status} addressHref={(x) => `/address/${x}`} txHref={(x) => `/tx/${x}`} addressLabel={(x) => names(x)?.label} />
            ) : (
              <Skeleton className="h-32" />
            )}
          </section>

          <Fields className="border-y border-line">
            <Field label="资产 ID">
              <HashText value={a.id} full className="text-fg" />
            </Field>
            <Field label="要求的签名">
              <SigAlgList algs={a.required_sigs} />
            </Field>
            <Field label="发行人">
              <Who address={a.issuer} />
            </Field>
            <Field label="当前持有人">
              <Who address={a.holder} />
            </Field>
            <Field label="资料承诺" hint="仓单资料的哈希。资料本身不上链。">
              <HashText value={a.commitment} head={14} tail={10} />
            </Field>
            <Field label="版本">
              <span className="num">{a.version}</span>
              <span className="ml-2 text-sm text-fg-3">每转让或核销一次加 1</span>
            </Field>
            <Field label="资料包">
              {a.package ? (
                <>
                  <span className="selectable block font-mono text-[0.8rem] break-all">{a.package}</span>
                  {a.recipients && <span className="mt-1 block text-sm text-fg-3">{a.recipients.length} 个账户能解开它</span>}
                </>
              ) : (
                <span className="text-fg-2">本机没有这张仓单的资料包。向发行人或上一任持有人要一份。</span>
              )}
            </Field>
          </Fields>
          <div className="p-6">
            <button type="button" className="btn" onClick={() => explore(`/asset/${a.id}`)}>
              <ExternalLink size={15} />
              在浏览器中查看
            </button>
          </div>
        </>
      )}
    </Drawer>
  );
}
