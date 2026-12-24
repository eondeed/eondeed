import { formatInt } from "@eondeed/sdk";
import { Panel, Segmented } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useSearchParams } from "react-router";
import { useApi } from "../api";
import { assetColumns, PagedTable } from "../lists";
import { PageTitle } from "../shell";

const STATUS = [
  { value: "", label: "全部" },
  { value: "active", label: "有效" },
  { value: "redeemed", label: "已核销" },
] as const;

const TIER = [
  { value: "", label: "不限等级" },
  { value: "single", label: "单签" },
  { value: "dual", label: "双签" },
] as const;

export function AssetsPage() {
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
        title="仓单"
        sub={
          count.data?.total !== undefined
            ? `符合条件的共 ${formatInt(count.data.total)} 张。仓单不可拆分，只能整张转让或核销。`
            : "仓单不可拆分，只能整张转让或核销。"
        }
        aside={
          <div className="flex flex-wrap gap-2">
            <Segmented
              label="按状态筛选"
              options={STATUS}
              value={status as (typeof STATUS)[number]["value"]}
              onChange={(v) => set("status", v)}
            />
            <Segmented
              label="按签名等级筛选"
              options={TIER}
              value={tier as (typeof TIER)[number]["value"]}
              onChange={(v) => set("tier", v)}
            />
          </div>
        }
      />
      <Panel flush>
        <PagedTable
          queryKey={["assets", "list", status, tier]}
          fetchPage={(before) => api.assets({ before, limit: 30, status, tier })}
          columns={assetColumns}
          rowKey={(a) => a.id}
          caption="仓单列表"
          emptyTitle={status || tier ? "没有符合条件的仓单" : "还没有仓单"}
          emptyHint={status || tier ? "放宽筛选条件再看。" : "发行人用钱包签发第一张仓单后，这里会列出来。"}
        />
      </Panel>
    </>
  );
}
