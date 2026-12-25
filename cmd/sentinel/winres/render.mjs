// Draws the PNG files of the icon from the SVG files, with Microsoft Edge:
//   node cmd/sentinel/winres/render.mjs
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import { fileURLToPath } from "node:url"

const { chromium } = createRequire(new URL("../../../web/package.json", import.meta.url))("@playwright/test")
const file = (name) => fileURLToPath(new URL(name, import.meta.url))
const browser = await chromium.launch({ channel: "msedge" })
const page = await browser.newPage()
for (const size of [16, 20, 24, 32, 40, 48, 64, 128, 256]) {
  const svg = readFileSync(file(size <= 24 ? "icon-small.svg" : "icon.svg"), "utf8")
  await page.setViewportSize({ width: size, height: size })
  await page.setContent(`<style>body{margin:0}svg{display:block;width:${size}px;height:${size}px}</style>${svg}`)
  await page.screenshot({ path: file(`icon${size}.png`), omitBackground: true })
}
await browser.close()
