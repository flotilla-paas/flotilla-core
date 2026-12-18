export type MetricRange = "5m" | "1h" | "24h";

export const METRIC_RANGES: MetricRange[] = ["5m", "1h", "24h"];

export function isMetricRange(value: string): value is MetricRange {
  return (METRIC_RANGES as string[]).includes(value);
}

export function downsampleSeries(values: number[], maxPoints = 60): number[] {
  if (values.length <= maxPoints) return values;
  const bucket = Math.ceil(values.length / maxPoints);
  const out: number[] = [];
  for (let i = 0; i < values.length; i += bucket) {
    const chunk = values.slice(i, i + bucket);
    out.push(chunk.reduce((sum, v) => sum + v, 0) / chunk.length);
  }
  return out;
}

export function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let n = value;
  let unit = 0;
  while (n >= 1024 && unit < units.length - 1) {
    n /= 1024;
    unit += 1;
  }
  return `${n.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`;
}
