import { Panel } from "@eondeed/ui";
import { useApi } from "../api";
import { useM } from "../i18n";
import { blockColumns, PagedTable } from "../lists";
import { PageTitle } from "../shell";

export function BlocksPage() {
  const m = useM().blocks;
  const api = useApi();
  return (
    <>
      <PageTitle title={m.title} sub={m.sub} />
      <Panel flush>
        <PagedTable
          queryKey={["blocks", "list"]}
          fetchPage={(before) => api.blocks({ before, limit: 30 })}
          columns={blockColumns}
          rowKey={(b) => b.height}
          caption={m.caption}
          emptyTitle={m.empty}
          emptyHint={m.emptyHint}
        />
      </Panel>
    </>
  );
}
