import { EmptyState, Panel } from "@eondeed/ui";
import { Link } from "react-router";
import { useM } from "../i18n";
import { to } from "../routes";

export function NotFoundPage() {
  const m = useM().notFound;
  return (
    <Panel>
      <EmptyState
        title={m.title}
        hint={m.hint}
        action={
          <Link to={to.home()} className="link">
            {m.home}
          </Link>
        }
      />
    </Panel>
  );
}
