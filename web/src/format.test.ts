import { expect, test } from "vitest"
import type { Drive } from "./api"
import { ago, byRisk, bytes, clock, confidenceText, count, lowest, NA, statusText, temperature } from "./format"

const now = new Date("2026-12-24T10:00:00Z")
const before = (ms: number) => new Date(now.getTime() - ms).toISOString()
const minute = 60_000

test("a missing value is not 0", () => {
  expect(NA).toBe("tidak tersedia")
  expect([temperature(null), bytes(null), count(null), confidenceText(null)]).toEqual([NA, NA, NA, NA])
  expect([temperature(0), bytes(0), count(0)]).toEqual(["0 °C", "0 B", "0"])
  expect(temperature(37)).toBe("37 °C")
})

test.each([
  [999, "999 B"],
  [1500, "1,5 kB"],
  [85.3e12, "85,3 TB"],
  [1_000_204_886_016, "1 TB"],
  [999_960_000_000, "1 TB"], // not "1.000 GB"
  [1172.04e12, "1.172 TB"], // the unit of a TBW rating
])("bytes %d", (value, text) => expect(bytes(value)).toBe(text))

test("count groups thousands", () => expect(count(28111)).toBe("28.111"))

test.each([
  [null, "belum pernah"],
  [before(-30_000), "baru saja"], // a clock that is slightly behind
  [before(-5 * minute), "baru saja"],
  [before(-5 * minute - 1), "waktu tidak diketahui"],
  ["", "waktu tidak diketahui"],
  [before(0), "baru saja"],
  [before(minute - 1), "baru saja"],
  [before(minute), "1 menit lalu"],
  [before(5 * minute), "5 menit lalu"],
  [before(60 * minute - 1), "59 menit lalu"],
  [before(60 * minute), "1 jam lalu"],
  [before(24 * 60 * minute - 1), "23 jam lalu"],
  [before(3 * 24 * 60 * minute), "3 hari lalu"],
])("ago %s", (iso, text) => expect(ago(iso, now)).toBe(text))

test("clock names the day only when it is another one", () => {
  const noon = new Date(2026, 11, 24, 12, 0)
  expect(clock(new Date(2026, 11, 24, 9, 5), noon)).toBe("09.05")
  expect(clock(new Date(2026, 11, 23, 9, 5), noon)).toMatch(/^23 Des\D+09\.05$/)
})

test("status and confidence", () => {
  expect((["no_issues", "attention", "elevated_risk", "critical", "unknown"] as const).map(statusText)).toEqual([
    "Tidak ada tanda masalah",
    "Perlu diperhatikan",
    "Risiko meningkat, pastikan backup",
    "Kritis, backup sekarang",
    "Tidak bisa dinilai",
  ])
  expect((["high", "medium", "low"] as const).map(confidenceText)).toEqual(["tinggi", "sedang", "rendah"])
})

test("drives are ordered by risk", () => {
  const drive = (id: string, score: number | null, model: string | null = "M") => ({ id, score, model }) as Drive
  const drives = [
    drive("z", 100),
    drive("n", null),
    drive("b", 40),
    drive("c2", 39, "B"),
    drive("c1", 39, "B"),
    drive("c0", 39, "A"),
    drive("d", 0),
    drive("m", null, "A"),
  ]
  const before = [...drives]
  expect(byRisk(drives).map((d) => d.id)).toEqual(["d", "c0", "c1", "c2", "m", "n", "b", "z"])
  expect(drives).toEqual(before)
})

test("lowest ignores drives without a score, and 0 is a score", () => {
  const drive = (id: string, score: number | null) => ({ id, score }) as Drive
  expect(lowest([drive("a", null), drive("b", 90), drive("c", 0), drive("d", 41)])?.id).toBe("c")
  expect(lowest([drive("a", null)])).toBeNull()
  expect(lowest([])).toBeNull()
})
