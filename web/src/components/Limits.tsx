import type { TemperatureLimits } from "../api"
import { temperature } from "../format"
import type { Limit } from "./Chart"

const source = (isDefault: boolean) => (isDefault ? "ambang bawaan" : "ambang drive")

// limitsOf names the limits that scoring uses, the lower one first.
export function limitsOf(limits: TemperatureLimits | null): Limit[] {
  if (limits === null) return []
  return [
    { value: limits.warn_c, label: source(limits.default) },
    { value: limits.crit_c, label: `batas kritis (${source(limits.crit_default)})` },
  ].sort((a, b) => a.value - b.value)
}

// exceeded gives the highest limit that value is above.
export function exceeded(value: number | null, limits: Limit[]): Limit | undefined {
  return value === null ? undefined : limits.findLast((l) => value > l.value)
}

export const limitText = ({ label, value }: Limit) => `${label} ${temperature(value)}`
export const aboveText = (limit: Limit) => `di atas ${limitText(limit)}`

// Heat is a temperature, marked when it is above a limit.
export function Heat({ value, limits }: { value: number | null; limits: TemperatureLimits | null }) {
  const above = exceeded(value, limitsOf(limits))
  if (!above) return temperature(value)
  return (
    <>
      <span className="hot">{temperature(value)}</span> <small>{aboveText(above)}</small>
    </>
  )
}
