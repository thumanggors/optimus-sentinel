import { execFileSync } from "node:child_process"
import { fileURLToPath } from "node:url"
import { build } from "vite"
import { devserver } from "./server"

// One build for all specs. The devserver has the dashboard embedded, so it comes last.
export default async function () {
  await build({ root: fileURLToPath(new URL("..", import.meta.url)), logLevel: "warn" })
  execFileSync("go", ["build", "-o", devserver, "./internal/devserver"], {
    cwd: fileURLToPath(new URL("../..", import.meta.url)),
    env: { ...process.env, CGO_ENABLED: "0" },
    stdio: "inherit",
  })
}
