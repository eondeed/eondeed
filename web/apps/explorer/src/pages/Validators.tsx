import { formatBytes, formatInt, type ValidatorRow } from "@eondeed/sdk";
import { AddressTag, DataTable, EmptyState, ErrorState, Meter, Panel, type Column } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { to } from "../routes";
import { PageTitle } from "../shell";

export function ValidatorsPage() {
  const api = useApi();
  const q = useQuery({ queryKey: ["validators"], queryFn: () => api.validators() });
  const data = q.data;
  const need = data ? Math.floor((data.total_power * 2) / 3) + 1 : 0;

  const columns: Column<ValidatorRow>[] = [
    { key: "who", header: "验证者", cell: (v) => <AddressTag address={v.operator} href={to.address(v.operator)} /> },
    {
      key: "power",
      header: "投票权",
      className: "w-52",
      cell: (v) => (
        <span className="grid grid-cols-[auto_1fr] items-center gap-3">
          <span className="num">
            {v.power}
            <span className="ml-1.5 text-fg-3">
              {data && data.total_power > 0 ? `${((v.power / data.total_power) * 100).toFixed(0)}%` : ""}
            </span>
          </span>
          <Meter value={v.power} max={data?.total_power ?? 0} label="投票权占比" />
        </span>
      ),
    },
    {
      key: "proposed",
      header: "提议的区块",
      align: "right",
      cell: (v) => <span className="num">{formatInt(v.proposed)}</span>,
    },
    {
      key: "signed",
      header: "签名参与",
      align: "right",
      cell: (v) =>
        data && data.blocks > 0 ? (
          <span className="num whitespace-nowrap">
            {((v.signed / data.blocks) * 100).toFixed(1)}%
            <span className="ml-1.5 text-fg-3 max-sm:hidden">
              {formatInt(v.signed)} / {formatInt(data.blocks)}
            </span>
          </span>
        ) : (
          <span className="text-fg-3">—</span>
        ),
    },
    {
      key: "key",
      header: "共识公钥",
      align: "right",
      hideBelow: "md",
      cell: (v) => (
        <span className="whitespace-nowrap text-fg-2">
          ML-DSA-65 <span className="num text-fg">{formatBytes(v.consensus_key_bytes)}</span>
        </span>
      ),
    },
  ];

  return (
    <>
      <PageTitle
        title="验证者"
        sub={
          data
            ? `${data.items.length} 个验证者，总投票权 ${data.total_power}。一个区块要拿到至少 ${need} 的投票权才算确认。`
            : "验证者集合在创世时固定。"
        }
      />
      <Panel flush>
        {q.isError ? (
          <ErrorState title="验证者列表没有取到" detail={q.error.message} onRetry={() => void q.refetch()} />
        ) : (
          <DataTable
            caption="验证者列表"
            columns={columns}
            rows={data?.items}
            rowKey={(v) => v.operator}
            empty={<EmptyState title="这条链没有验证者" />}
          />
        )}
      </Panel>
      <p className="mt-4 max-w-[72ch] text-sm text-fg-2">
        共识投票用 ML-DSA-65 签名，每个签名 3,309 字节。签名参与是指这位验证者的签名进了多少个区块的提交证书。
        证书只需要凑够三分之二，所以略低于 100% 是正常的。
      </p>
    </>
  );
}
