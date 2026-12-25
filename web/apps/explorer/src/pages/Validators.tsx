import { formatBytes, formatInt, type ValidatorRow } from "@eondeed/sdk";
import { AddressTag, DataTable, HashText, Meter, type Column } from "@eondeed/ui";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "../api";
import { useM } from "../i18n";
import { Empty, Failed, PageTitle, Section } from "../layout";
import { to } from "../routes";

export function ValidatorsPage() {
  const m = useM().validators;
  const api = useApi();
  const q = useQuery({ queryKey: ["validators"], queryFn: () => api.validators() });
  const data = q.data;
  const need = data ? Math.floor((data.total_power * 2) / 3) + 1 : 0;

  const columns: Column<ValidatorRow>[] = [
    {
      key: "who",
      header: m.who,
      cell: (v) => (
        <>
          <AddressTag address={v.operator} href={to.address(v.operator)} className="max-sm:hidden" />
          <HashText value={v.operator} href={to.address(v.operator)} copy={false} head={3} tail={3} className="sm:hidden" />
        </>
      ),
    },
    {
      key: "power",
      header: m.power,
      className: "sm:w-52",
      cell: (v) => (
        <span className="grid items-center sm:grid-cols-[auto_1fr] sm:gap-3">
          <span className="num">
            {v.power}
            <span className="ml-1.5 text-fg-3">
              {data && data.total_power > 0 ? `${((v.power / data.total_power) * 100).toFixed(0)}%` : ""}
            </span>
          </span>
          <span className="max-sm:hidden">
            <Meter value={v.power} max={data?.total_power ?? 0} label={m.share} />
          </span>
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
      header: (
        <>
          <span className="max-sm:hidden">{m.signed}</span>
          <span className="sm:hidden">{m.signedShort}</span>
        </>
      ),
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
      <Section>
        {q.isError ? (
          <Failed title={m.loadError} error={q.error} onRetry={() => void q.refetch()} />
        ) : (
          <DataTable
            caption={m.caption}
            columns={columns}
            rows={data?.items}
            rowKey={(v) => v.operator}
            empty={<Empty title={m.empty} />}
          />
        )}
        <p className="lede mt-8">{m.note}</p>
      </Section>
    </>
  );
}
