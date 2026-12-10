"use client";

import {
  FilterHorizontalIcon,
  Shield01Icon,
  UnfoldMoreIcon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useMemo, useState } from "react";

import { buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "@/lib/utils";

import { EXCEPTIONS, type ExceptionAction } from "./data";
import { formatTime } from "./format";
import { Panel } from "./panel";

const ACTIONS: Record<ExceptionAction, { label: string; className: string }> = {
  held: {
    label: "Held",
    className: "border-red-500/25 bg-red-500/10 text-red-700 dark:text-red-400",
  },
  escalated: {
    label: "Escalated",
    className:
      "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
  },
  retried: {
    label: "Retried",
    className:
      "border-blue-500/25 bg-blue-500/10 text-blue-700 dark:text-blue-400",
  },
};

const ACTION_KEYS = Object.keys(ACTIONS) as ExceptionAction[];

const CELL = "h-10 px-3 align-middle";
const HEAD = "font-normal text-muted-foreground text-xs";

function ActionBadge({ action }: Readonly<{ action: ExceptionAction }>) {
  const { label, className } = ACTIONS[action];
  return (
    <span
      className={cn(
        "inline-flex h-6 items-center rounded-md border px-2 font-medium text-xs",
        className,
      )}
    >
      {label}
    </span>
  );
}

/**
 * Today's payments a control stopped, newest first, filtered by what happened
 * next. A table from 576px; narrower, each exception is a stacked row.
 */
export function ExceptionsPanel() {
  const [newestFirst, setNewestFirst] = useState(true);
  const [shown, setShown] = useState<Set<ExceptionAction>>(
    () => new Set(ACTION_KEYS),
  );

  const rows = useMemo(
    () =>
      EXCEPTIONS.filter((row) => shown.has(row.action)).sort((a, b) =>
        newestFirst ? b.minutes - a.minutes : a.minutes - b.minutes,
      ),
    [newestFirst, shown],
  );

  const toggleAction = (action: ExceptionAction, checked: boolean) =>
    setShown((current) => {
      const next = new Set(current);
      if (checked) {
        next.add(action);
      } else {
        next.delete(action);
      }
      return next;
    });

  return (
    <Panel
      actions={
        <DropdownMenu>
          <DropdownMenuTrigger
            className={cn(
              buttonVariants({ size: "sm", variant: "outline" }),
              "@2xl:h-7 h-9",
            )}
          >
            <HugeiconsIcon aria-hidden="true" icon={FilterHorizontalIcon} />
            Filter
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end" className="w-44">
            <DropdownMenuGroup>
              <DropdownMenuLabel>Show actions</DropdownMenuLabel>
              {ACTION_KEYS.map((action) => (
                <DropdownMenuCheckboxItem
                  checked={shown.has(action)}
                  key={action}
                  onCheckedChange={(checked) =>
                    toggleAction(action, checked === true)
                  }
                >
                  {ACTIONS[action].label}
                </DropdownMenuCheckboxItem>
              ))}
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      }
      icon={Shield01Icon}
      title="Payment Exceptions"
    >
      <div className="@xl:hidden">
        <div className="flex h-10 items-center justify-between border-b px-3 text-muted-foreground text-xs">
          <button
            className="-ml-2 inline-flex h-9 items-center gap-1 rounded-md px-2 outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
            onClick={() => setNewestFirst((current) => !current)}
            type="button"
          >
            {newestFirst ? "Newest first" : "Oldest first"}
            <HugeiconsIcon
              aria-hidden="true"
              className="size-3"
              icon={UnfoldMoreIcon}
            />
          </button>
          <span>Action</span>
        </div>
        <ul className="text-xs">
          {rows.map((row) => (
            <li
              className="flex flex-col gap-1 border-b px-3 py-2.5 last:border-0"
              key={row.id}
            >
              <div className="flex h-6 items-center gap-2">
                <span className="shrink-0 font-medium tabular-nums">
                  {formatTime(row.minutes)}
                </span>
                <span className="min-w-0 truncate text-muted-foreground">
                  {row.payee}
                </span>
                <span className="ml-auto shrink-0">
                  <ActionBadge action={row.action} />
                </span>
              </div>
              <p className="truncate">{row.rule}</p>
              <p className="truncate text-muted-foreground">“{row.memo}”</p>
            </li>
          ))}
          {rows.length === 0 ? (
            <li className="px-3 py-8 text-center text-muted-foreground">
              No exceptions match the filter.
            </li>
          ) : null}
        </ul>
      </div>

      <div className="@xl:block hidden overflow-x-auto">
        <table className="w-full min-w-130 table-fixed text-xs">
          <colgroup>
            <col className="w-24" />
            <col className="w-28" />
            <col />
            <col />
            <col className="w-24" />
          </colgroup>
          <thead>
            <tr className="border-b">
              <th
                aria-sort={newestFirst ? "descending" : "ascending"}
                className={cn(CELL, HEAD, "text-left")}
              >
                <button
                  className="inline-flex items-center gap-1 rounded-sm outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                  onClick={() => setNewestFirst((current) => !current)}
                  type="button"
                >
                  Time
                  <HugeiconsIcon
                    aria-hidden="true"
                    className="size-3"
                    icon={UnfoldMoreIcon}
                  />
                </button>
              </th>
              <th className={cn(CELL, HEAD, "text-left")}>Payee_ID</th>
              <th className={cn(CELL, HEAD, "text-left")}>Exception / Rule</th>
              <th className={cn(CELL, HEAD, "text-left")}>Memo</th>
              <th className={cn(CELL, HEAD, "text-right")}>Action</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr
                className="border-b transition-colors last:border-0 hover:bg-muted/30"
                key={row.id}
              >
                <td className={cn(CELL, "truncate tabular-nums")}>
                  {formatTime(row.minutes)}
                </td>
                <td className={cn(CELL, "truncate text-muted-foreground")}>
                  {row.payee}
                </td>
                <td className={cn(CELL, "truncate")}>{row.rule}</td>
                <td className={cn(CELL, "truncate text-muted-foreground")}>
                  “{row.memo}”
                </td>
                <td className={cn(CELL, "text-right")}>
                  <ActionBadge action={row.action} />
                </td>
              </tr>
            ))}
            {rows.length === 0 ? (
              <tr>
                <td
                  className="px-3 py-8 text-center text-muted-foreground"
                  colSpan={5}
                >
                  No exceptions match the filter.
                </td>
              </tr>
            ) : null}
          </tbody>
        </table>
      </div>
    </Panel>
  );
}
