import { Panel } from "@eondeed/ui";
import { useApi } from "../api";
import { blockColumns, PagedTable } from "../lists";
import { PageTitle } from "../shell";

export function BlocksPage() {
  const api = useApi();
  return (
    <>
      <PageTitle title="区块" sub="每个区块由一位验证者提议，拿到超过三分之二投票权的签名后确认。" />
      <Panel flush>
        <PagedTable
          queryKey={["blocks", "list"]}
          fetchPage={(before) => api.blocks({ before, limit: 30 })}
          columns={blockColumns}
          rowKey={(b) => b.height}
          caption="区块列表"
          emptyTitle="还没有区块"
          emptyHint="节点出第一个块之后，这里会开始滚动。"
        />
      </Panel>
    </>
  );
}
