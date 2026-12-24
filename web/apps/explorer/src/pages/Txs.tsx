import { txTypeLabel, type TxType } from "@eondeed/sdk";
import { Panel, Segmented, SizeLegend } from "@eondeed/ui";
import { useSearchParams } from "react-router";
import { useApi } from "../api";
import { useM } from "../i18n";
import { PagedTable, txColumns } from "../lists";
import { PageTitle } from "../shell";

const TYPES: readonly (TxType | "")[] = ["", "PAY", "ISSUE", "TRANSFER", "REDEEM", "REGISTER"];

export function TxsPage() {
  const { common, txs: m } = useM();
  const api = useApi();
  const [params, setParams] = useSearchParams();
  const type = params.get("type") ?? "";
  return (
    <>
      <PageTitle
        title={m.title}
        sub={m.sub}
        aside={
          <Segmented
            label={m.filter}
            options={TYPES.map((value) => ({ value, label: value ? txTypeLabel(value) : common.all }))}
            value={type as TxType | ""}
            onChange={(v) => setParams(v ? { type: v } : {}, { replace: true })}
          />
        }
      />
      <Panel aside={<SizeLegend />} flush>
        <PagedTable
          queryKey={["txs", "list", type]}
          fetchPage={(before) => api.txs({ before, limit: 30, type })}
          columns={txColumns}
          rowKey={(t) => t.txid}
          caption={m.caption}
          emptyTitle={type ? m.noneOfType : m.empty}
          emptyHint={type ? m.noneOfTypeHint : m.emptyHint}
        />
      </Panel>
    </>
  );
}
