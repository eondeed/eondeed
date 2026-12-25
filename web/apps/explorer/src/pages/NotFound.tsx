import { Link } from "react-router";
import { useM } from "../i18n";
import { Empty, Section } from "../layout";
import { to } from "../routes";

export function NotFoundPage() {
  const m = useM().notFound;
  return (
    <Section>
      <Empty
        page
        title={m.title}
        hint={m.hint}
        action={
          <Link to={to.home()} className="button">
            {m.home}
          </Link>
        }
      />
    </Section>
  );
}
