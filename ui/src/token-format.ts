const scales = { K: 1e3, M: 1e6, B: 1e9 } as const;
export const tokenUnits = ["Exact", "K", "M", "B", "Auto"] as const;
export type TokenUnit = (typeof tokenUnits)[number];

const integer = new Intl.NumberFormat("en", { maximumFractionDigits: 0 });
const decimal = new Intl.NumberFormat("en", { maximumFractionDigits: 2 });

export function formatTokens(value: number | undefined, unit: TokenUnit): string {
  if (value == null || !Number.isFinite(value)) return "—";
  const magnitude = Math.abs(value);
  if (unit === "Exact" || (unit === "Auto" && magnitude <= scales.K)) {
    return integer.format(value);
  }
  const suffix = unit === "Auto"
    ? magnitude >= scales.B ? "B" : magnitude >= scales.M ? "M" : "K"
    : unit;
  const scaled = value / scales[suffix];
  if (value !== 0 && Math.abs(scaled) < 0.01) {
    return `${value < 0 ? ">-" : "<"}0.01${suffix}`;
  }
  return `${decimal.format(scaled)}${suffix}`;
}
