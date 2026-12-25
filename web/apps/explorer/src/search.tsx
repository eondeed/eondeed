import { apiErrorText, shortHash, type SearchMatch } from "@eondeed/sdk";
import { cx } from "@eondeed/ui";
import { LoaderCircle, Search, X } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { Link, useNavigate } from "react-router";
import { useApi } from "./api";
import { useM } from "./i18n";
import { toSearchHit } from "./routes";

interface Request {
  term: string;
  submit: boolean;
}

/** 联想和提交共用一次请求。新输入、关闭、换页时，旧请求不能再展开结果或触发跳转。 */
export function SearchBox({ large = false }: { large?: boolean }) {
  const m = useM().shell;
  const api = useApi();
  const navigate = useNavigate();
  const listId = useId();
  const input = useRef<HTMLInputElement>(null);
  const [q, setQ] = useState("");
  const [compact, setCompact] = useState(false);
  useEffect(() => {
    if (!large) return;
    const media = window.matchMedia("(max-width: 60rem)");
    const sync = () => setCompact(media.matches);
    sync();
    media.addEventListener("change", sync);
    return () => media.removeEventListener("change", sync);
  }, [large]);

  const [request, setRequest] = useState<Request | null>(null);
  const [loading, setLoading] = useState(false);
  const [matches, setMatches] = useState<SearchMatch[]>([]);
  const [active, setActive] = useState(-1);
  const [problem, setProblem] = useState<{ error?: unknown } | null>(null);
  const message = problem && (problem.error === undefined ? m.searchNone : apiErrorText(problem.error));

  function close() {
    setRequest(null);
    setLoading(false);
    setProblem(null);
    setMatches([]);
    setActive(-1);
  }

  function suggest(value: string) {
    close();
    const term = value.trim().toLowerCase();
    // 高度可以只有一位，其他前缀从四位开始匹配。
    if (/^(?:\d+|[a-f\d]{4,})$/.test(term)) setRequest({ term, submit: false });
  }

  useEffect(() => {
    const shortcut = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "/" || e.ctrlKey || e.metaKey || e.altKey || e.isComposing || e.defaultPrevented) return;
      if ((e.target as HTMLElement)?.closest('input, textarea, select, [contenteditable]')) return;
      e.preventDefault();
      input.current?.scrollIntoView({ block: "center" });
      input.current?.focus();
      input.current?.select();
    };
    document.addEventListener("keydown", shortcut);
    return () => document.removeEventListener("keydown", shortcut);
  }, []);

  useEffect(() => {
    if (!request) return;
    let stale = false;
    const timer = setTimeout(async () => {
      setLoading(true);
      try {
        const result = await api.search(request.term);
        if (stale) return;
        if (result.kind && request.submit) {
          close();
          setQ("");
          navigate(toSearchHit(result.kind, result.ref));
          return;
        }
        const hits = result.kind ? [{ kind: result.kind, ref: result.ref }] : result.matches;
        setMatches(hits);
        if (!hits.length && request.submit) setProblem({});
      } catch (error) {
        if (!stale) setProblem({ error });
      } finally {
        if (!stale) setLoading(false);
      }
    }, request.submit ? 0 : 180);
    return () => {
      stale = true;
      clearTimeout(timer);
    };
  }, [request, api, navigate]);

  function submit(e: FormEvent) {
    e.preventDefault();
    input.current?.focus();
    const term = q.trim().toLowerCase();
    if (!term) return;
    const hit = matches[active];
    close();
    if (hit) {
      setQ("");
      navigate(toSearchHit(hit.kind, hit.ref));
    } else {
      setRequest({ term, submit: true });
    }
  }

  function keyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.nativeEvent.isComposing) return;
    if (e.key === "Escape") {
      close();
      return;
    }
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    if (!matches.length) return suggest(q);
    const i = e.key === "ArrowDown" ? (active + 1) % matches.length : (active <= 0 ? matches.length : active) - 1;
    setActive(i);
    document.getElementById(`${listId}-${i}`)?.scrollIntoView({ block: "nearest" });
  }

  return (
    <form
      role="search"
      onSubmit={submit}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) close();
      }}
      className={cx("search", large && "search-large")}
    >
      <input
        ref={input}
        value={q}
        onChange={(e) => {
          setQ(e.target.value);
          suggest(e.target.value);
        }}
        onFocus={() => q && !request && suggest(q)}
        onKeyDown={keyDown}
        role="combobox"
        aria-label={m.search}
        aria-autocomplete="list"
        aria-keyshortcuts="/"
        aria-controls={matches.length ? listId : undefined}
        aria-expanded={!!matches.length}
        aria-activedescendant={active >= 0 ? `${listId}-${active}` : undefined}
        aria-busy={loading}
        placeholder={large && !compact ? m.searchPlaceholder : m.searchShort}
        spellCheck={false}
        autoComplete="off"
        autoCapitalize="none"
        enterKeyHint="search"
      />
      {q ? (
        <button
          type="button"
          aria-label={m.clear}
          className="search-clear"
          onMouseDown={(e) => e.preventDefault()}
          onClick={() => {
            input.current?.focus();
            setQ("");
            close();
          }}
        >
          <X size={17} />
        </button>
      ) : (
        <kbd aria-hidden>/</kbd>
      )}
      <button
        type="submit"
        className="search-go"
        aria-label={m.search}
        onMouseDown={(e) => e.preventDefault()}
      >
        {loading ? <LoaderCircle aria-hidden className="size-5 animate-spin" /> : <Search aria-hidden className="size-5" />}
        {large && <span className="max-sm:hidden">{m.submit}</span>}
      </button>
      {message && <p role="status" className="search-results px-4 py-3 text-fg-2">{message}</p>}
      {matches.length > 0 && (
        <ul className="search-results" id={listId} role="listbox" aria-label={m.search}>
          {matches.map((hit, i) => (
            <li key={hit.kind + hit.ref} role="presentation">
              <Link
                role="option"
                id={`${listId}-${i}`}
                aria-selected={i === active}
                tabIndex={-1}
                to={toSearchHit(hit.kind, hit.ref)}
                onMouseDown={(e) => e.preventDefault()}
                onClick={() => {
                  setQ("");
                  close();
                }}
                className="flex items-center gap-4 px-4 py-3 hover:bg-line aria-selected:bg-line"
              >
                <span className="shrink-0 text-fg-2">{m.kind[hit.kind]}</span>
                <span className="truncate font-mono text-[0.86em]">
                  {hit.kind === "block" ? m.atHeight(Number(hit.ref)) : shortHash(hit.ref, 20, 12)}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </form>
  );
}
