import { useApi } from "../api";
import { useM } from "../i18n";
import { PageTitle, Section } from "../layout";
import { blockColumns, PagedTable } from "../lists";

export function BlocksPage() {
  const m = useM().blocks;
  const api = useApi();
  return (
    <>
      <PageTitle title={m.title} sub={m.sub} />
      <Section>
        <PagedTable
          queryKey={["blocks", "list"]}
          fetchPage={(before) => api.blocks({ before, limit: 30 })}
          columns={blockColumns}
          rowKey={(b) => b.height}
          caption={m.caption}
          emptyTitle={m.empty}
          emptyHint={m.emptyHint}
        />
      </Section>
    </>
  );
}
