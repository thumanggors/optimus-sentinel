import type { Page } from "@playwright/test"
import { noOverflow, noSeriousViolations, widths } from "./checks"
import { expect, type Server, test } from "./server"

async function open(page: Page, server: Server, width: number) {
  const problems: string[] = []
  page.on("console", (m) => m.type() === "error" && problems.push(m.text()))
  page.on("pageerror", (e) => problems.push(String(e)))
  await page.setViewportSize({ width, height: 800 })
  await page.goto(await server.url())
  await expect(page.getByRole("heading", { level: 1, name: "Ringkasan" })).toBeVisible()
  return problems
}

const loaded = (page: Page) => expect(page.getByRole("region", { name: "Counter error" })).toBeVisible()

for (const width of widths) {
  test.describe(`${width} px`, () => {
    test("shows the sample drives", async ({ page, server }) => {
      const problems = await open(page, server, width)
      await loaded(page)
      await expect(page.getByRole("region", { name: "Drive", exact: true }).getByRole("listitem")).toHaveCount(5)
      const lowest = page.getByRole("region", { name: "Skor drive terendah" })
      await expect(lowest).toContainText("Contoh NVMe 2TB")
      await expect(lowest).toContainText("Kritis, backup sekarang")
      await expect(lowest).toContainText("1 drive tidak bisa dinilai")
      await expect(page.getByRole("link", { name: /^\d+ alert aktif$/ })).toBeVisible()
      await noOverflow(page)
      await noSeriousViolations(page)
      expect(problems).toEqual([])
    })

    test("text at 200% is not cut off", async ({ page, server }) => {
      await open(page, server, width)
      await loaded(page)
      await page.evaluate(() => document.documentElement.style.setProperty("font-size", "200%"))
      await noOverflow(page)
    })

    test("every page is reached with Tab, with a visible focus", async ({ page, server }) => {
      await open(page, server, width)
      const names = ["Ringkasan", "Suhu", "Riwayat alert", "Pengaturan"]
      for (const name of names) {
        await page.keyboard.press("Tab")
        const link = page.getByRole("navigation").getByRole("link", { name })
        await expect(link).toBeFocused()
        await expect(link).toBeVisible()
        await expect(link).toHaveCSS("outline-style", "solid")
        await expect(link).toHaveCSS("outline-width", "2px")
      }
      await page.keyboard.press("Enter")
      await expect(page.getByRole("heading", { level: 1, name: "Pengaturan" })).toBeVisible()
      await noOverflow(page)
      await noSeriousViolations(page)
    })

    test("a card opens its drive from the keyboard", async ({ page, server }) => {
      await open(page, server, width)
      await loaded(page)
      const link = page.getByRole("region", { name: "Drive", exact: true }).getByRole("link").first()
      await link.focus()
      await page.keyboard.press("Shift+Tab")
      await page.keyboard.press("Tab") // the browser marks only a focus by keyboard
      const outline = await link.evaluate((e) => getComputedStyle(e, "::after").outlineStyle)
      expect(outline).toBe("solid")
      await page.keyboard.press("Enter")
      await expect(page).toHaveURL(/#\/drive\/.+$/)
    })

    test("empty", async ({ page, emptyServer }) => {
      const problems = await open(page, emptyServer, width)
      await expect(page.getByText("Belum ada drive yang terbaca.")).toBeVisible()
      await noOverflow(page)
      await noSeriousViolations(page)
      expect(problems).toEqual([])
    })

    test("a lost connection keeps the data", async ({ page, server }) => {
      await page.clock.install()
      await open(page, server, width)
      await loaded(page)
      await page.route("**/api/**", (route) => route.abort())
      await page.clock.runFor(61_000)
      await expect(page.getByText(/^Tidak terhubung ke service, data terakhir dari \d\d\.\d\d$/)).toBeVisible()
      await expect(page.getByRole("region", { name: "Drive", exact: true }).getByRole("listitem")).toHaveCount(5)
      await noOverflow(page)
      await noSeriousViolations(page)
    })
  })
}

// The check above has to find what it is there for.
for (const [name, style] of [
  ["hidden", ".card { height: 2rem; overflow: hidden }"],
  ["spilling", "h1 { height: 0.5rem }"],
  ["too wide", ".card { width: 200vw }"],
] as const) {
  test(`cut off text is noticed: ${name}`, async ({ page, server }) => {
    await open(page, server, 1280)
    await loaded(page)
    await page.evaluate((css) => {
      const sheet = new CSSStyleSheet()
      sheet.replaceSync(css)
      document.adoptedStyleSheets.push(sheet)
    }, style)
    await expect(noOverflow(page)).rejects.toThrow()
  })
}

test("motion only for those who want it", async ({ page, server }) => {
  const moving = () =>
    page.evaluate(
      () =>
        [...document.querySelectorAll("*")].filter((e) => {
          const s = getComputedStyle(e)
          return s.transitionDuration.split(", ").some((d) => d !== "0s") || s.animationName !== "none"
        }).length,
    )
  await page.emulateMedia({ reducedMotion: "no-preference" })
  await open(page, server, 1280)
  await loaded(page)
  expect(await moving()).toBeGreaterThan(0)
  await page.emulateMedia({ reducedMotion: "reduce" })
  expect(await moving()).toBe(0)
})
