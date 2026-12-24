import { apiErrorText, formatBytes, formatInt, type ValidatorRow } from "@eondeed/sdk";
import { AddressTag, DataTable, EmptyState, ErrorState, Meter, Panel, type Column } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { useM } from "../i18n";
import { to } from "../routes";
import { PageTitle } from "../shell";

export function ValidatorsPage() {
  const m = useM().validators;
  const api = useApi();
  const q = useQuery({ queryKey: ["validators"], queryFn: () => api.validators() });
  const data = q.data;
  const need = data ? Math.floor((data.total_power * 2) / 3) + 1 : 0;

  const columns: Column<ValidatorRow>[] = [
    { key: "who", header: m.who, cell: (v) => <AddressTag address={v.operator} href={to.address(v.operator)} /> },
    {
      key: "power",
      header: m.power,
      className: "w-52",
      cell: (v) => (
        <span className="grid grid-cols-[auto_1fr] items-center gap-3">
          <span className="num">
            {v.power}
            <span className="ml-1.5 text-fg-3">
              {data && data.total_power > 0 ? `${((v.power / data.total_power) * 100).toFixed(0)}%` : ""}
            </span>
          </span>
          <Meter value={v.power} max={data?.total_power ?? 0} label={m.share} />
        </span>
      ),
    },
    {
      key: "proposed",
      header: m.proposed,
      align: "right",
      cell: (v) => <span className="num">{formatInt(v.proposed)}</span>,
    },
    {
      key: "signed",
      header: m.signed,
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
      header: m.key,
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
        title={m.title}
        sub={
          data
            ? m.sub(data.items.length, data.total_power, need)
            : m.subLoading
        }
      />
      <Panel flush>
        {q.isError ? (
          <ErrorState title={m.loadError} detail={apiErrorText(q.error)} onRetry={() => void q.refetch()} />
        ) : (
          <DataTable
            caption={m.caption}
            columns={columns}
            rows={data?.items}
            rowKey={(v) => v.operator}
            empty={<EmptyState title={m.empty} />}
          />
        )}
      </Panel>
      <p className="mt-4 max-w-[72ch] text-sm text-fg-2">
        {m.note}
      </p>
    </>
  );
}
