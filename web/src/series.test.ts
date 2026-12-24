import { afterEach, beforeEach, expect, test } from "vitest"
import type { Point, ReadStatus } from "./api"
import { days, summary, toSeries, writtenPerDay } from "./series"
import { point } from "./testdata"

const minute = 60_000
const hour = 60 * minute
const zone = process.env.TZ

beforeEach(() => {
  process.env.TZ = "Asia/Jakarta" // UTC+7 all year
})

afterEach(() => {
  if (zone === undefined) delete process.env.TZ
  else process.env.TZ = zone
})

const start = Date.UTC(2026, 11, 20)
const every = (ms: number, n: number, from = start) => Array.from({ length: n }, (_, i) => from + i * ms)
const temperatures = (times: number[]) => times.map((t, i) => point({ taken_at: new Date(t).toISOString(), temperature_c: 30 + (i % 5) }))
const pick = (p: Point) => p.temperature_c

test("a gap of 9 hours in readings of every 15 minutes gives one null", () => {
  const before = every(15 * minute, 40)
  const [x, y] = toSeries(temperatures([...before, ...every(15 * minute, 40, before.at(-1)! + 9 * hour)]), pick)
  expect(y.filter((v) => v === null)).toHaveLength(1)
  expect(y[40]).toBeNull()
  expect(x).toHaveLength(81)
  expect(x[39]! < x[40]! && x[40]! < x[41]!).toBe(true)
  expect(x[0]).toBe(start / 1000)
})

test.each([
  ["evenly every 6 hours", every(6 * hour, 20), 0],
  ["55 minutes missing", [...every(5 * minute, 10), ...every(5 * minute, 10, start + 100 * minute)], 0],
  ["65 minutes missing", [...every(5 * minute, 10), ...every(5 * minute, 10, start + 110 * minute)], 1],
  ["one reading", every(hour, 1), 0],
  ["none", [], 0],
])("nulls of readings %s", (_, times, nulls) => {
  expect(toSeries(temperatures(times), pick)[1].filter((v) => v === null)).toHaveLength(nulls)
})

test("a reading that did not succeed is no value, and no 0", () => {
  const points = temperatures(every(15 * minute, 4))
  points[1] = { ...points[1]!, status: "failed", temperature_c: 0 }
  points[2] = { ...points[2]!, status: "standby", temperature_c: null }
  expect(toSeries(points, pick)[1]).toEqual([30, null, null, 33])
})

test("the summary has the newest value with its time, not that of a later failure", () => {
  expect(summary([5, 9, 2, null])).toEqual({ count: 3, latest: 2, lowest: 2, highest: 1 })
  expect(summary([5, 9, 2, null], (i) => i === 2)).toEqual({ count: 3, latest: 2, lowest: 0, highest: 1 })
  expect(summary([5], () => true)).toEqual({ count: 1, latest: 0, lowest: null, highest: 0 })
  expect(summary([null, null])).toBeNull()
  expect(summary([])).toBeNull()
})

// counters makes points of "day hour:minute" in local time, and their counter.
type Row = [when: string, bytes: number | null, status?: ReadStatus]
const counters = (rows: Row[], month = "2026-12") =>
  rows.map(([when, bytes_written, status = "ok"]) =>
    point({ taken_at: new Date(`${month}-${when.replace(" ", "T")}:00`).toISOString(), status, bytes_written }),
  )
const perDay = (rows: Row[], month?: string) => writtenPerDay(counters(rows, month)).map(({ day, bytes }) => [day, bytes])

test("each day has what was written since the last reading of the day before", () => {
  // The first is a Sunday, 17.00 UTC is midnight.
  expect(perDay([["20 23:15", 100], ["20 23:45", 110], ["21 00:15", 130], ["21 00:45", 135], ["21 01:15", 135]])).toEqual([
    ["2026-12-20", 10],
    ["2026-12-21", 25],
  ])
})

test("a day on which nothing was written is 0", () => {
  expect(perDay([["20 23:30", 7], ["21 00:15", 7], ["21 00:45", 7]])).toEqual([
    ["2026-12-20", null],
    ["2026-12-21", 0],
  ])
})

test("a drive read only once has no amount for that day", () => {
  expect(perDay([["20 10:00", 5e12]])).toEqual([["2026-12-20", null]])
  expect(writtenPerDay([])).toEqual([])
})

test("a counter that falls gives null for its day, not less than 0", () => {
  expect(perDay([["20 10:00", 100], ["20 10:15", 120], ["20 10:30", 5], ["20 10:45", 9], ["20 23:59", 20], ["21 00:14", 30], ["21 00:29", 31]])).toEqual([
    ["2026-12-20", null],
    ["2026-12-21", 11],
  ])
})

const since = (rows: Row[]) => writtenPerDay(counters(rows)).map(({ day, bytes, sinceDay }) => [day.slice(-2), bytes, sinceDay?.slice(-2) ?? null])

test("what was written in a gap over midnight counts for the day of the next reading, which says since when", () => {
  const evening: Row[] = [["20 20:00", 0], ["20 20:15", 10], ["20 20:30", 20]]
  expect(since([...evening, ["21 07:00", 25], ["21 07:15", 30], ["21 23:55", 40], ["22 00:10", 41]])).toEqual([
    ["20", 20, null],
    ["21", 20, "20"],
    ["22", 1, null],
  ])
  // Days in between have no reading, which is not 0.
  expect(since([...evening, ["23 07:00", 25], ["23 07:15", 30]])).toEqual([
    ["20", 20, null],
    ["21", null, null],
    ["22", null, null],
    ["23", 10, "20"],
  ])
})

test("a computer that is off every night has an amount for each day but the first", () => {
  const rows = [20, 21, 22, 23].flatMap((d): Row[] => [[`${d} 08:00`, d * 10], [`${d} 08:15`, d * 10 + 1], [`${d} 08:30`, d * 10 + 4]])
  expect(since(rows)).toEqual([
    ["20", 4, null],
    ["21", 10, "20"],
    ["22", 10, "21"],
    ["23", 10, "22"],
  ])
})

test("a drive that sleeps in between has a gap as well", () => {
  const asleep = ["20 22:15", "20 22:45", "20 23:15", "20 23:45", "21 00:15", "21 00:45"].map((t): Row => [t, null, "standby"])
  expect(since([["20 21:45", 1], ...asleep, ["21 01:15", 9]])).toEqual([
    ["20", null, null],
    ["21", 8, "20"],
  ])
})

test("a counter that fell over a gap gives null, and no day before", () => {
  expect(since([["20 20:00", 5], ["20 20:15", 10], ["21 07:00", 3], ["21 07:15", 9]])).toEqual([
    ["20", 5, null],
    ["21", null, null],
  ])
})

test("a gap within one day counts for that day", () => {
  expect(perDay([["20 08:00", 0], ["20 08:15", 10], ["20 08:30", 20], ["20 17:00", 50]])).toEqual([["2026-12-20", 50]])
})

test("days without a successful reading are there, and are not 0", () => {
  expect(
    perDay([["20 10:00", 5], ["20 10:15", 6], ["20 10:30", 7], ["21 10:00", 0, "failed"], ["22 10:00", null, "standby"], ["24 10:00", 7], ["24 10:15", 9], ["24 10:30", 9], ["25 09:00", null]]),
  ).toEqual([
    ["2026-12-20", 2],
    ["2026-12-21", null],
    ["2026-12-22", null],
    ["2026-12-23", null],
    ["2026-12-24", 2],
    ["2026-12-25", null],
  ])
})

test("readings far apart by themselves have no gap", () => {
  expect(since([["20 10:00", 0], ["21 10:00", 5], ["22 10:00", 9]])).toEqual([
    ["20", null, null],
    ["21", 5, null],
    ["22", 4, null],
  ])
})

test("2000 points of 1000 days have an amount for every day but the first", () => {
  const points = every(12 * hour, 2000).map((t, i) => point({ taken_at: new Date(t).toISOString(), bytes_written: i * 10 }))
  const out = writtenPerDay(points)
  expect(out.length).toBeGreaterThanOrEqual(1000)
  expect(out.slice(1, -1).every((d) => d.bytes === 20 && d.sinceDay === null)).toBe(true)
})

test("days are those of the calendar, also when the clocks change and a month ends", () => {
  process.env.TZ = "America/New_York" // 2026-11-01 has 25 hours
  const rows: Row[] = [["31 23:45", 0], ["31 23:59", 1]]
  const points = [...counters(rows, "2026-10"), ...counters([["01 00:14", 3], ["01 23:45", 10], ["01 23:59", 11], ["02 00:14", 20]], "2026-11")]
  expect(writtenPerDay(points)).toEqual([
    { day: "2026-10-31", bytes: 1, sinceDay: null },
    { day: "2026-11-01", bytes: 10, sinceDay: null },
    { day: "2026-11-02", bytes: 9, sinceDay: null },
  ])
})

test("days lists every day once", () => {
  process.env.TZ = "America/New_York"
  expect(days(new Date(2026, 9, 31, 23, 59), new Date(2026, 10, 3, 0, 1))).toEqual(["2026-10-31", "2026-11-01", "2026-11-02", "2026-11-03"])
})
