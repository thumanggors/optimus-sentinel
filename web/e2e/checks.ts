import type { Page } from "@playwright/test"
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import type { AxeResults } from "axe-core"
import { expect } from "./server"

const axe = readFileSync(createRequire(import.meta.url).resolve("axe-core/axe.min.js"), "utf8")

export const widths = [1280, 480]

export async function noOverflow(page: Page) {
  const cut = await page.evaluate(() => {
    const root = document.documentElement
    const found = [...document.querySelectorAll<HTMLElement>("body *")].filter((e) => {
      const box = e.getBoundingClientRect()
      const style = getComputedStyle(e)
      const clips = style.overflowX !== "visible" && e.scrollWidth > e.clientWidth + 1
      // What scrolls can still be read. A line may be a bit higher than its box.
      const hides = style.overflowY === "hidden" || style.overflowY === "clip"
      const hasText = [...e.childNodes].some((n) => n.nodeType === Node.TEXT_NODE && n.textContent!.trim() !== "")
      const room = hides ? 1 : parseFloat(style.fontSize) / 3
      const cutBelow = e instanceof HTMLElement && e.clientHeight > 0 && (hides || hasText) && e.scrollHeight > e.clientHeight + room
      return clips || cutBelow || box.right > root.clientWidth + 1 || box.left < -1
    })
    return [root.scrollWidth - root.clientWidth, ...found.map((e) => e.outerHTML.slice(0, 120))]
  })
  expect(cut).toEqual([0])
}

export async function noSeriousViolations(page: Page) {
  await page.evaluate(axe) // a script element would be blocked by the CSP
  const { violations } = await page.evaluate(
    () => (window as unknown as { axe: { run(): Promise<AxeResults> } }).axe.run(),
  )
  expect(
    violations
      .filter((v) => v.impact === "serious" || v.impact === "critical")
      .map((v) => [v.id, v.nodes.map((n) => n.html)]),
  ).toEqual([])
}
