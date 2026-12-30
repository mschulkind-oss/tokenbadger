import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import { PD } from "./constants";

export type SortDir = "asc" | "desc";

export interface DataTableColumn<T> {
  key: string;
  label: string;
  align?: "left" | "right";
  numeric?: boolean;
  sortValue?: (row: T) => string | number | null | undefined;
  render: (row: T) => ReactNode;
}

export interface DataTableProps<T> {
  columns: DataTableColumn<T>[];
  rows: T[];
  rowKey: (row: T, index: number) => string;
  initialSortKey?: string;
  initialSortDir?: SortDir;
  onRowClick?: (row: T) => void;
  emptyMessage?: string;
  ariaLabel?: string;
  className?: string;
}

export function DataTable<T>({
  columns,
  rows,
  rowKey,
  initialSortKey,
  initialSortDir = "desc",
  onRowClick,
  emptyMessage = "No activity in window.",
  ariaLabel,
  className = "",
}: DataTableProps<T>) {
  const [sortKey, setSortKey] = useState<string | undefined>(initialSortKey);
  const [sortDir, setSortDir] = useState<SortDir>(initialSortDir);

  const sortedRows = useMemo(() => {
    if (!sortKey) return rows;
    const col = columns.find((c) => c.key === sortKey);
    if (!col?.sortValue) return rows;
    const getVal = col.sortValue;
    return [...rows].sort((a, b) => {
      const av = getVal(a);
      const bv = getVal(b);
      const aMissing = av === null || av === undefined || av === "";
      const bMissing = bv === null || bv === undefined || bv === "";
      if (aMissing && bMissing) return 0;
      if (aMissing) return 1;
      if (bMissing) return -1;
      let cmp: number;
      if (typeof av === "number" && typeof bv === "number") {
        cmp = av - bv;
      } else {
        cmp = String(av).localeCompare(String(bv));
      }
      return sortDir === "asc" ? cmp : -cmp;
    });
  }, [rows, columns, sortKey, sortDir]);

  const handleSort = (col: DataTableColumn<T>) => {
    if (!col.sortValue) return;
    if (sortKey === col.key) {
      setSortDir((prev) => (prev === "desc" ? "asc" : "desc"));
    } else {
      setSortKey(col.key);
      setSortDir("desc");
    }
  };

  if (rows.length === 0) {
    return (
      <div className="tb-surface-state" role="status">
        {emptyMessage}
      </div>
    );
  }

  return (
    <div className={`tb-table-wrap ${className}`.trim()}>
      <table className="tb-table" aria-label={ariaLabel}>
        <thead>
          <tr>
            {columns.map((col) => {
              const sortable = Boolean(col.sortValue);
              const active = sortKey === col.key;
              return (
                <th
                  key={col.key}
                  data-align={col.align ?? (col.numeric ? "right" : "left")}
                  aria-sort={
                    active
                      ? sortDir === "asc"
                        ? "ascending"
                        : "descending"
                      : undefined
                  }
                >
                  {sortable ? (
                    <button
                      type="button"
                      onClick={() => handleSort(col)}
                      style={{
                        background: "none",
                        border: "none",
                        color: "inherit",
                        font: "inherit",
                        cursor: "pointer",
                        padding: 0,
                      }}
                    >
                      {col.label}
                      {active ? (sortDir === "asc" ? " ▲" : " ▼") : ""}
                    </button>
                  ) : (
                    col.label
                  )}
                </th>
              );
            })}
          </tr>
        </thead>
        <tbody>
          {sortedRows.map((row, idx) => (
            <tr
              key={rowKey(row, idx)}
              data-clickable={onRowClick ? "true" : undefined}
              tabIndex={onRowClick ? 0 : undefined}
              onClick={onRowClick ? () => onRowClick(row) : undefined}
              onKeyDown={
                onRowClick
                  ? (e) => {
                      if (
                        e.target !== e.currentTarget &&
                        e.target instanceof Element &&
                        e.target.closest("a,button,input,select,textarea")
                      ) {
                        return;
                      }
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        onRowClick(row);
                      }
                    }
                  : undefined
              }
            >
              {columns.map((col) => {
                const rendered = col.render(row);
                const cell =
                  rendered === null || rendered === undefined
                    ? PD.UNKNOWN_LABEL
                    : rendered;
                return (
                  <td
                    key={col.key}
                    data-align={col.align ?? (col.numeric ? "right" : "left")}
                    className={col.numeric ? "tb-num" : undefined}
                  >
                    {cell}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
