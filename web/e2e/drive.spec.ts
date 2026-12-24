import type { Page } from "@playwright/test"
import { noOverflow, noSeriousViolations, widths } from "./checks"
import { expect, type Server, test } from "./server"

// open collects what the console says, which includes violations of the CSP.
async function open(page: Page, server: Server, width: number, hash = "") {
  const problems: string[] = []
  page.on("console", (m) => (m.type() === "error" || m.type() === "warning") && problems.push(m.text()))
  page.on("pageerror", (e) => problems.push(String(e)))
  await page.setViewportSize({ width, height: 800 })
  await page.goto(await server.url())
  await expect(page.getByRole("heading", { level: 1, name: "Ringkasan" })).toBeVisible()
  if (hash) await page.evaluate((h) => (location.hash = h), hash)
  return problems
}

async function openDrive(page: Page, server: Server, width: number, name: string) {
  const problems = await open(page, server, width)
  await page.getByRole("region", { name: "Drive", exact: true }).getByRole("link", { name }).click()
  await expect(page.getByRole("heading", { level: 1, name })).toBeVisible()
  await expect(page.getByText("Memuat riwayat")).toHaveCount(0)
  await expect(page.getByRole("heading", { level: 3 }).first()).toBeVisible()
  return problems
}

const chart = (page: Page, title: string) => page.getByRole("heading", { level: 3, name: title, exact: true }).locator("..")

for (const width of widths) {
  test.describe(`${width} px`, () => {
    for (const [name, wear] of [
      ["Contoh NVMe 1TB", "Lebih dari 5 tahun"],
      ["Contoh NVMe 2TB", "hari"],
      ["Contoh HDD 4TB", "Tidak ada perkiraan untuk HDD."],
      ["Contoh USB tanpa SMART", "Belum bisa diperkirakan"],
    ] as const) {
      test(`details of ${name}`, async ({ page, server }) => {
        const problems = await openDrive(page, server, width, name)
        await expect(page.getByRole("region", { name: "Perkiraan keausan" })).toContainText(wear)
        await noOverflow(page)
        await noSeriousViolations(page)
        expect(problems).toEqual([])
      })
    }

    test("temperature page", async ({ page, server }) => {
      const problems = await open(page, server, width, "#/temperature")
      await expect(page.locator(".panel")).toHaveCount(5)
      await expect(page.getByText("Memuat riwayat")).toHaveCount(0)
      await expect(page.locator("canvas")).toHaveCount(3) // the HDD sleeps, and one reports none
      await noOverflow(page)
      await noSeriousViolations(page)
      expect(problems).toEqual([])
    })

    test("text at 200% is not cut off", async ({ page, server }) => {
      await openDrive(page, server, width, "Contoh NVMe 2TB")
      await page.evaluate(() => document.documentElement.style.setProperty("font-size", "200%"))
      const drawnAgain = () =>
        page.locator(".plot").evaluateAll((plots) => plots.every((p) => p.clientHeight === 416 && p.querySelector("canvas")!.clientHeight === 416))
      await expect.poll(drawnAgain).toBe(true)
      await noOverflow(page)
    })
  })
}

// line describes the drawn line of a chart: the runs of columns of the plot without
// a pixel in one of its colours, as shares of the width of the plot.
const gaps = (page: Page, title: string) =>
  chart(page, title).locator("canvas").evaluate((canvas: HTMLCanvasElement) => {
    const ratio = canvas.width / canvas.clientWidth
    const outer = canvas.getBoundingClientRect()
    const plot = canvas.closest(".plot")!.querySelector(".u-over")!.getBoundingClientRect()
    const [left, width] = [Math.round((plot.left - outer.left) * ratio), Math.round(plot.width * ratio)]
    const [top, height] = [Math.round((plot.top - outer.top) * ratio), Math.round(plot.height * ratio)]
    const { data } = canvas.getContext("2d")!.getImageData(left, top, width, height)
    const drawn = (x: number) => {
      for (let y = 0; y < height; y++) {
        const [r, g, b] = data.subarray((y * width + x) * 4)
        if (Math.max(r!, g!, b!) - Math.min(r!, g!, b!) > 100) return true // the rest is grey
      }
      return false
    }
    const found: { from: number; share: number }[] = []
    let from = -1
    for (let x = 0; x <= width; x++) {
      const empty = x < width && !drawn(x)
      if (empty && from < 0) from = x
      if (!empty && from >= 0) {
        if (x - from > 2) found.push({ from: from / width, share: (x - from) / width })
        from = -1
      }
    }
    return found
  })

test("the line of the temperature is interrupted where the sample data has a gap", async ({ page, server }) => {
  await openDrive(page, server, 1280, "Contoh NVMe 1TB")
  await page.getByRole("button", { name: "30 hari" }).click()
  await expect(chart(page, "Suhu").getByText("Garis terputus")).toBeVisible()
  await expect.poll(() => gaps(page, "Suhu")).toHaveLength(1)
  const [gap] = await gaps(page, "Suhu")
  // 9 of 720 hours, 18 days after the first sample, which is an hour before the chart.
  expect(gap!.share).toBeGreaterThan(8 / 720)
  expect(gap!.share).toBeLessThan(10.5 / 720)
  expect(gap!.from).toBeCloseTo((18 * 24 - 1) / 720, 2)
})

// colours counts the pixels of the data in a chart.
const colours = (page: Page, title: string) =>
  chart(page, title).locator("canvas").evaluate((canvas: HTMLCanvasElement) => {
    const { data } = canvas.getContext("2d")!.getImageData(0, 0, canvas.width, canvas.height)
    const found = { cyan: 0, amber: 0 }
    for (let i = 0; i < data.length; i += 4) {
      const [r, , b] = data.subarray(i)
      if (b! - r! > 100) found.cyan++
      if (r! - b! > 100) found.amber++
    }
    return found
  })

for (const [name, value, want] of [
  ["below the limit", () => 40, { cyan: true, amber: false }],
  ["at the limit", () => 50, { cyan: true, amber: false }],
  ["above the limit", () => 55, { cyan: false, amber: true }],
  ["one of them above the limit", (i: number) => (i === 400 ? 55 : 40), { cyan: true, amber: true }],
] as const) {
  test(`readings between two missing ones are drawn: ${name}`, async ({ page, server }) => {
    await page.route("**/history?**", (route) => {
      const points = Array.from({ length: 672 }, (_, i) => ({
        taken_at: new Date(Date.now() - (671 - i) * 15 * 60_000).toISOString(),
        status: i % 4 === 0 ? "ok" : "standby",
        temperature_c: i % 4 === 0 ? value(i) : null,
      }))
      return route.fulfill({ json: { range: "7d", points } })
    })
    await openDrive(page, server, 1280, "Contoh HDD 4TB") // its limit is 50
    await expect.poll(() => colours(page, "Suhu").then(({ cyan, amber }) => cyan + amber)).toBeGreaterThan(168 * 9)
    const { cyan, amber } = await colours(page, "Suhu")
    expect({ cyan: cyan > 0, amber: amber > 0 }).toEqual(want)
  })
}

test("a chart follows the width of the window", async ({ page, server }) => {
  await openDrive(page, server, 1280, "Contoh NVMe 1TB")
  const canvas = chart(page, "Suhu").locator("canvas")
  const fits = () => canvas.evaluate((c) => [c.clientWidth, Math.abs(c.clientWidth - c.closest(".plot")!.clientWidth) <= 1])
  const [wide] = await fits()
  await page.setViewportSize({ width: 600, height: 800 })
  await expect.poll(async () => (await fits())[0]).toBeLessThan(wide as number)
  expect((await fits())[1]).toBe(true)
  await noOverflow(page)
  await page.setViewportSize({ width: 1280, height: 800 })
  await expect.poll(async () => (await fits())[0]).toBe(wide)
})

test("the pointer shows the value of its time", async ({ page, server }) => {
  await openDrive(page, server, 1280, "Contoh NVMe 1TB")
  const suhu = chart(page, "Suhu")
  const value = suhu.locator(".chart-value")
  await expect(value).toBeHidden()
  await suhu.locator(".u-over").hover()
  await expect(value).toHaveText(/^\d+ °C\d+ \w+, \d\d\.\d\d$/)
})

test("the rating is saved from the keyboard, and refused with a reason", async ({ page, server }) => {
  const problems = await openDrive(page, server, 1280, "Contoh NVMe 2TB")
  const field = page.getByLabel("Rating TBW (TB)")
  await field.fill("0")
  await field.press("Enter")
  await expect(page.getByRole("alert")).toContainText("Isi angka di atas 0")
  await noSeriousViolations(page)
  await field.fill("1.200,5")
  await field.press("Enter")
  await expect(page.getByText("Tersimpan: 1.200,5 TB.")).toBeVisible()
  await page.reload()
  await expect(field).toHaveValue("1200,5")
  await field.fill("")
  await field.press("Enter")
  await expect(page.getByText("Rating dikosongkan.")).toBeVisible()
  expect(problems).toEqual([])
})

test("a drive that does not exist", async ({ page, server }) => {
  await open(page, server, 1280, "#/drive/tidak-ada")
  await expect(page.getByRole("heading", { level: 1, name: "Drive tidak ditemukan" })).toBeVisible()
  await noSeriousViolations(page)
  await page.getByRole("main").getByRole("link", { name: "Buka Ringkasan" }).click()
  await expect(page.getByRole("heading", { level: 1, name: "Ringkasan" })).toBeVisible()
})
