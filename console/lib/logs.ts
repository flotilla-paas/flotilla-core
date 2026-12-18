export interface LogQuery {
  tail: number;
  since: string;
  filter: string;
  follow: boolean;
}

export const MAX_LOG_LINES = 1000;

export function parseLogQuery(search: string): LogQuery {
  const params = new URLSearchParams(search.startsWith("?") ? search.slice(1) : search);
  const tailRaw = Number.parseInt(params.get("tail") ?? "200", 10);
  const tail = Number.isFinite(tailRaw) ? Math.min(Math.max(tailRaw, 1), MAX_LOG_LINES) : 200;
  return {
    tail,
    since: params.get("since") ?? "",
    filter: params.get("filter") ?? "",
    follow: params.get("follow") === "true",
  };
}

export function filterLogLines(lines: string[], filter: string, tail: number): string[] {
  const filtered = filter ? lines.filter((line) => line.includes(filter)) : lines;
  return filtered.slice(-Math.min(Math.max(tail, 1), MAX_LOG_LINES));
}

export function parseSSEBlock(block: string): { event: string; data: string; id: number } | null {
  let event = "message";
  let data = "";
  let id = 0;
  for (const line of block.split("\n")) {
    if (line.startsWith("event:")) event = line.slice(6).trim();
    else if (line.startsWith("data:")) data += line.slice(5).trim();
    else if (line.startsWith("id:")) id = Number.parseInt(line.slice(3).trim(), 10) || 0;
  }
  if (!data) return null;
  return { event, data, id };
}
