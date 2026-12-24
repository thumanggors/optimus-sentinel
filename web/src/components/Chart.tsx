import { type ReactNode, useEffect, useRef } from "react"
import uPlot from "uplot"
import { dateAndTime, dateText, monthText, timeText } from "../format"
import { summary } from "../series"
import { aboveText, exceeded, limitText } from "./Limits"

export type Limit = { value: number; label: string }

// Bar is about the amount of one day. partial: it does not have the whole day.
// since: the day from which on it counts, if that is an earlier one.
export type Bar = { partial: boolean; since: string | null }

type Props = {
  x: number[] // seconds, or the noon of each day for bars
  y: (number | null)[]
  from: number // seconds, what the chart covers even where nothing was read
  to: number
  format(v: number): string
  bars?: Bar[] // one for each value; without them it is a line
  // The lowest one first. Values above that one are marked.
  limits?: Limit[]
  note?: ReactNode
}

const dashes = [[6, 4], [2, 3]]
const unknownDash = [3, 3]

// Chart draws one series. Canvas is nothing to a screen reader, and the values under
// the pointer are nothing to a keyboard, so what matters is in the summary as text.
export function Chart({ x, y, from, to, format, bars, limits = [], note }: Props) {
  const plot = useRef<HTMLDivElement>(null)
  const levels = limits.map((l) => l.value).join()

  useEffect(() => {
    const element = plot.current!
    const at = levels === "" ? [] : levels.split(",").map(Number)
    let chart: uPlot | undefined
    let rem = 0
    const fit = () => {
      const size = { width: element.clientWidth, height: element.clientHeight }
      const textSize = parseFloat(getComputedStyle(document.documentElement).fontSize)
      if (chart && textSize === rem) return chart.setSize(size)
      chart?.destroy()
      rem = textSize
      chart = new uPlot({ ...size, ...options({ y, from, to, format, bars, levels: at, rem }) }, [x, y], element)
    }
    const observer = new ResizeObserver(fit) // calls it at once as well
    observer.observe(element)
    return () => {
      observer.disconnect()
      chart?.destroy()
    }
  }, [x, y, from, to, format, bars, levels])

  const found = summary(y, (i) => bars?.[i]!.partial ?? false)!
  const value = (i: number, withTime = bars !== undefined) => {
    const v = y[i]!
    const above = exceeded(v, limits)
    const more = [withTime && timeOf(x[i]!, bars?.[i]), above && aboveText(above)].filter(Boolean).join(", ")
    return (
      <>
        <span className={above && "hot"}>{format(v)}</span>
        {more && <small> {more}</small>}
      </>
    )
  }
  return (
    <div className="chart">
      <div ref={plot} className="plot" aria-hidden="true" />
      <ul className="chart-key">
        {limits.map((l, i) => (
          <li key={l.label}>
            <Dashed dash={dashes[i]!} />
            {limitText(l)}
          </li>
        ))}
        {bars && y.includes(null) && (
          <li>
            <Dashed dash={unknownDash} />
            tidak diketahui
          </li>
        )}
      </ul>
      <dl className="chart-summary">
        <div>
          <dt>Terbaru</dt>
          <dd>{value(found.latest, true)}</dd>
        </div>
        <div>
          <dt>Terendah</dt>
          <dd>{found.lowest === null ? <small>belum ada hari yang lengkap</small> : value(found.lowest)}</dd>
        </div>
        <div>
          <dt>Tertinggi</dt>
          <dd>{value(found.highest)}</dd>
        </div>
      </dl>
      {note && <p className="dim chart-note">{note}</p>}
    </div>
  )
}

// timeOf is the time of a value, or the day of a bar.
function timeOf(x: number, bar: Bar | undefined): string {
  const at = new Date(x * 1000)
  if (bar === undefined) return dateAndTime(at)
  return bar.since === null ? dateText(at) : `${dateText(at)}, sejak ${bar.since}`
}

function Dashed({ dash }: { dash: number[] }) {
  return (
    <svg className="key-line" viewBox="0 0 24 4" aria-hidden="true">
      <path d="M0 2H24" strokeDasharray={dash.join(" ")} />
    </svg>
  )
}

type Drawing = Pick<Props, "y" | "from" | "to" | "format" | "bars"> & { levels: number[]; rem: number }

const steps = Array.from({ length: 16 }, (_, i) => [1, 2, 5].map((n) => n * 10 ** i)).flat()
const day = 86_400 // seconds

function options({ y, from, to, format, bars, levels, rem }: Drawing): Omit<uPlot.Options, "width" | "height"> {
  const css = getComputedStyle(document.documentElement)
  const [line, high, dim, grid, surface] = ["--cyan", "--amber", "--dim", "--line", "--panel"].map((name) => css.getPropertyValue(name))
  const font = `${0.75 * rem}px ${css.getPropertyValue("--body")}`
  const warn = levels[0]

  // Amber from the limit upwards, cyan below.
  const stroke = (u: uPlot) => {
    if (warn === undefined || !y.some((v) => v !== null && v > warn)) return line!
    const { top, height } = u.bbox
    const share = Math.min(1, Math.max(0, (u.valToPos(warn, "y", true) - top) / height))
    const colours = u.ctx.createLinearGradient(0, top, 0, top + height)
    colours.addColorStop(share, high!)
    colours.addColorStop(share, line!)
    return colours
  }

  // A line needs two values side by side, so one between two missing ones gets a point
  // even where uPlot leaves the points out for want of room.
  const alone = y.flatMap((v, i) => (v !== null && (y[i - 1] ?? null) === null && (y[i + 1] ?? null) === null ? [i] : []))

  const horizontal = (u: uPlot, value: number, left: number, right: number, dash: number[], width: number) => {
    const { ctx } = u
    const px = uPlot.pxRatio
    ctx.save()
    ctx.strokeStyle = dim!
    ctx.lineWidth = width * px
    ctx.setLineDash(dash.map((n) => n * px))
    const top = u.valToPos(value, "y", true)
    ctx.beginPath()
    ctx.moveTo(left, top)
    ctx.lineTo(right, top)
    ctx.stroke()
    ctx.restore()
  }
  const drawLimits = (u: uPlot) =>
    levels.forEach((level, i) => horizontal(u, level, u.bbox.left, u.bbox.left + u.bbox.width, dashes[i]!, 1.5))
  // A day with nothing written and one that is not known both have no bar.
  const drawDays = (u: uPlot) =>
    u.data[0].forEach((noon, i) => {
      if (y[i] !== null && y[i] !== 0) return
      const [left, right] = [-0.35, 0.35].map((d) => u.valToPos(noon + d * day, "x", true))
      horizontal(u, 0, left!, right!, y[i] === null ? unknownDash : [], 2)
    })

  const known = [...y.filter((v) => v !== null), ...levels]
  const lowest = levels.length > 0 ? Math.floor((Math.min(...known) - 2) / 10) * 10 : 0
  const highest = Math.max(...known)
  return {
    legend: { show: false },
    padding: [0.5 * rem, 1.5 * rem, 0, 0],
    scales: {
      x: { range: [from, to] },
      // From 0, except for temperatures, where the distance to the limits counts.
      y: { range: levels.length > 0 ? [lowest, Math.ceil((highest + 2) / 10) * 10] : [0, Math.max(highest * 1.1, 1)] },
    },
    axes: [
      {
        font,
        stroke: dim,
        size: 2 * rem,
        space: 4 * rem,
        grid: { show: false },
        ticks: { stroke: grid, width: 1, size: 4 },
        border: { show: true, stroke: grid, width: 1 },
        ...(bars && { splits: (u: uPlot) => someDays(u, rem) }),
        values: (_, splits, _axis, _space, step) => splits.map((s) => timeLabel(new Date(s * 1000), bars ? day : step)),
      },
      {
        font,
        stroke: dim,
        size: (u, labels) => {
          if (!labels) return 3 * rem
          u.ctx.save()
          u.ctx.font = `${0.75 * rem * uPlot.pxRatio}px ${css.getPropertyValue("--body")}`
          const widest = Math.max(...labels.map((l) => u.ctx.measureText(l).width))
          u.ctx.restore()
          return Math.ceil(widest / uPlot.pxRatio + 0.75 * rem)
        },
        space: 2.5 * rem,
        incrs: steps,
        grid: { stroke: grid, width: 1 },
        ticks: { show: false },
        gap: 0.375 * rem,
        values: (_, splits) => splits.map(format),
      },
    ],
    series: [
      {},
      bars
        ? { fill: line, width: 0, paths: uPlot.paths.bars!({ size: [0.7, 24], radius: [0.15, 0] }), points: { show: false } }
        : { stroke, width: 2, points: { size: 6, fill: stroke, stroke, filter: (_u, _i, show) => (show ? null : alone) } },
    ],
    cursor: {
      y: false,
      drag: { x: false, y: false },
      points: { show: !bars, size: 9, width: 2, fill: line, stroke: surface },
    },
    plugins: [pointerValue(format, bars)],
    hooks: { drawAxes: [drawLimits], draw: [bars ? drawDays : () => {}] },
  }
}

// someDays gives as many of the days as there is room for their dates.
function someDays(u: uPlot, rem: number): number[] {
  const days = [...u.data[0]]
  const each = Math.max(1, Math.ceil((days.length * 4 * rem) / Math.max(1, u.over.clientWidth || u.width)))
  return days.filter((_, i) => (days.length - 1 - i) % each === 0)
}

function timeLabel(at: Date, step: number): string {
  if (step >= 28 * day) return monthText(at)
  const midnight = at.getHours() === 0 && at.getMinutes() === 0
  return step >= day || midnight ? dateText(at) : timeText(at)
}

// pointerValue shows the value under the pointer, with its time.
function pointerValue(format: (v: number) => string, bars: Bar[] | undefined): uPlot.Plugin {
  const box = document.createElement("div")
  const value = document.createElement("strong")
  const time = document.createElement("span")
  box.className = "chart-value"
  box.append(value, time)
  return {
    hooks: {
      ready: (u) => {
        box.hidden = true
        u.over.append(box)
      },
      setCursor: (u) => {
        const { idx, left = -1 } = u.cursor
        box.hidden = idx == null || left < 0
        if (box.hidden) return
        const v = u.data[1]![idx!]
        value.textContent = v == null ? (bars ? "tidak diketahui" : "tidak ada data") : format(v)
        time.textContent = timeOf(u.data[0][idx!]!, bars?.[idx!])
        const beside = left > u.over.clientWidth / 2 ? left - box.offsetWidth - 12 : left + 12
        box.style.transform = `translate(${Math.max(0, beside)}px, 0)`
      },
    },
  }
}
