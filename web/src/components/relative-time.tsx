// SPDX-License-Identifier: BSD-2-Clause
import { format, formatDistanceToNowStrict } from "date-fns";
import { useEffect, useState } from "react";

export function RelativeTime({
  date,
  className,
  tickMs = 30_000,
}: {
  date: Date | number | string | null | undefined;
  className?: string;
  tickMs?: number;
}) {
  const [, setTick] = useState(0);
  useEffect(() => {
    const id = setInterval(() => setTick((t) => t + 1), tickMs);
    return () => clearInterval(id);
  }, [tickMs]);

  if (date === null || date === undefined) return <span className={className}>never</span>;
  const d = date instanceof Date ? date : new Date(date);
  if (Number.isNaN(d.getTime())) return <span className={className}>unknown</span>;
  return (
    <time dateTime={d.toISOString()} title={format(d, "yyyy-MM-dd HH:mm:ss")} className={className}>
      {formatDistanceToNowStrict(d, { addSuffix: true })}
    </time>
  );
}
