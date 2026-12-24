import { EmptyState, Panel } from "@eondeed/ui";
import { Link } from "react-router";
import { to } from "../routes";

export function NotFoundPage() {
  return (
    <Panel>
      <EmptyState
        title="没有这个页面"
        hint="地址可能输错了。可以用顶部的搜索框按高度或 ID 查找。"
        action={
          <Link to={to.home()} className="link">
            回到总览
          </Link>
        }
      />
    </Panel>
  );
}
