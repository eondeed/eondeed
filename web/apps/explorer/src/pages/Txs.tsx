import type { TxType } from "@eondeed/sdk";
import { Panel, Segmented, SizeLegend } from "@eondeed/ui";
import { useSearchParams } from "react-router";
import { useApi } from "../api";
import { PagedTable, txColumns } from "../lists";
import { PageTitle } from "../shell";

const TYPES = [
  { value: "", label: "全部" },
  { value: "PAY", label: "转账" },
  { value: "ISSUE", label: "签发" },
  { value: "TRANSFER", label: "转让" },
  { value: "REDEEM", label: "核销" },
  { value: "REGISTER", label: "登记" },
] as const satisfies readonly { value: TxType | ""; label: string }[];

export function TxsPage() {
  const api = useApi();
  const [params, setParams] = useSearchParams();
  const type = params.get("type") ?? "";
  return (
    <>
      <PageTitle
        title="交易"
        sub="字节条按比例画出每笔交易的构成。带 SLH-DSA 签名的交易要长出一大截。"
        aside={
          <Segmented
            label="按类型筛选"
            options={TYPES}
            value={type as (typeof TYPES)[number]["value"]}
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
          caption="交易列表"
          emptyTitle={type ? "没有这种类型的交易" : "还没有交易"}
          emptyHint={type ? "换一种类型，或者看全部交易。" : "用钱包登记账户或签发仓单后，交易会出现在这里。"}
        />
      </Panel>
    </>
  );
}
