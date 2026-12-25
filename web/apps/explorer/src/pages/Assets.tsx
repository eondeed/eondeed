import { statusLabel, tierLabel } from "@eondeed/sdk";
import { Segmented } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { useApi } from "../api";
import { useM } from "../i18n";
import { PageTitle, Section } from "../layout";
import { assetColumns, PagedTable } from "../lists";

const STATUS = ["", "active", "redeemed"] as const;
const TIER = ["", "single", "dual"] as const;

export function AssetsPage() {
  const { common, assets: m } = useM();
  const api = useApi();
  const [params, setParams] = useSearchParams();
  const status = params.get("status") ?? "";
  const tier = params.get("tier") ?? "";
  const set = (key: string, value: string) => {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  };
  const count = useQuery({
    queryKey: ["assets", "count", status, tier],
    queryFn: () => api.assets({ status, tier, limit: 1 }),
  });
  return (
    <>
      <PageTitle
        title={m.title}
        sub={
          count.data?.total !== undefined
            ? m.subCount(count.data.total)
            : m.sub
        }
        aside={
          <div className="flex flex-wrap gap-2">
            <Segmented
              label={m.byStatus}
              options={STATUS.map((value) => ({ value, label: value ? statusLabel(value) : common.all }))}
              value={status as (typeof STATUS)[number]}
              onChange={(v) => set("status", v)}
            />
            <Segmented
              label={m.byTier}
              options={TIER.map((value) => ({ value, label: value ? tierLabel(value) : m.anyTier }))}
              value={tier as (typeof TIER)[number]}
              onChange={(v) => set("tier", v)}
            />
          </div>
        }
      />
      <Section>
        <PagedTable
          queryKey={["assets", "list", status, tier]}
          fetchPage={(before) => api.assets({ before, limit: 30, status, tier })}
          columns={assetColumns}
          rowKey={(a) => a.id}
          caption={m.caption}
          emptyTitle={status || tier ? m.none : m.empty}
          emptyHint={status || tier ? m.noneHint : m.emptyHint}
        />
      </Section>
    </>
  );
}
