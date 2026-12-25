import type { ReactNode } from "react";
import { cx, Skeleton } from "./core";

export interface Column<T> {
  key: string;
  header: ReactNode;
  cell: (row: T) => ReactNode;
  align?: "left" | "right";
  /** 窄屏时隐藏。 */
  hideBelow?: "sm" | "md" | "lg";
  className?: string;
}

const hide = { sm: "max-sm:hidden", md: "max-md:hidden", lg: "max-lg:hidden" };

export function DataTable<T>({
  columns,
  rows,
  rowKey,
  loading = false,
  empty,
  caption,
}: {
  columns: Column<T>[];
  rows: T[] | undefined;
  rowKey: (row: T) => string | number;
  loading?: boolean;
  empty?: ReactNode;
  /** 给读屏用的表格说明。 */
  caption: string;
}) {
  const cellClass = (c: Column<T>) =>
    cx("py-3 not-first:pl-3 sm:not-first:pl-6 [&>*]:align-middle", c.align === "right" && "text-right", c.hideBelow && hide[c.hideBelow], c.className);
  if (!loading && rows && rows.length === 0) return <>{empty}</>;
  return (
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-[0.95rem]">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr className="border-b border-line-strong text-left text-fg-2">
            {columns.map((c) => (
              <th key={c.key} scope="col" className={cx(cellClass(c), "font-normal whitespace-nowrap")}>
                {c.header}
              </th>
            ))}
          </tr>
        </thead>
        <tbody className="divide-y divide-line-strong">
          {rows
            ? rows.map((r) => (
                <tr key={rowKey(r)}>
                  {columns.map((c) => (
                    <td key={c.key} className={cellClass(c)}>
                      {c.cell(r)}
                    </td>
                  ))}
                </tr>
              ))
            : Array.from({ length: 6 }, (_, i) => (
                <tr key={i}>
                  {columns.map((c) => (
                    <td key={c.key} className={cellClass(c)}>
                      <Skeleton className="h-4 w-full max-w-28" />
                    </td>
                  ))}
                </tr>
              ))}
        </tbody>
      </table>
    </div>
  );
}
