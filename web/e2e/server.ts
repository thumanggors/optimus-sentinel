import { test as base } from "@playwright/test"
import { spawn } from "node:child_process"
import { once } from "node:events"
import { createInterface } from "node:readline"
import { fileURLToPath } from "node:url"

export const devserver = fileURLToPath(new URL("../.e2e/devserver.exe", import.meta.url))

export type Server = {
  url(): Promise<string> // a new one, each can be opened once
  stop(): Promise<void>
}

// startServer starts a devserver of its own, on a free port.
export async function startServer(...args: string[]): Promise<Server> {
  const child = spawn(devserver, args, { stdio: ["pipe", "pipe", "inherit"] })
  const exited = once(child, "exit")
  const urls: string[] = []
  let wake = () => {}
  let ended = false
  const lines = createInterface(child.stdout)
  lines.on("line", (line) => {
    if (line.startsWith("URL: ")) urls.push(line.slice("URL: ".length))
    wake()
  })
  lines.on("close", () => {
    ended = true
    wake()
  })
  const next = async () => {
    while (urls.length === 0) {
      if (ended) throw new Error("the devserver has ended")
      await new Promise<void>((done) => (wake = done))
    }
    return urls.shift()!
  }
  await next() // may have expired by the time it is needed
  return {
    url() {
      child.stdin.write("\n")
      return next()
    },
    // It removes its folder only when asked to stop, not when killed.
    async stop() {
      child.stdin.write("q\n")
      const timer = setTimeout(() => child.kill(), 10_000)
      await exited
      clearTimeout(timer)
    },
  }
}

// Each worker has servers of its own, so that tests which change settings do not
// disturb the others.
export const test = base.extend<{}, { server: Server; emptyServer: Server }>({
  server: [
    async ({}, use) => {
      const server = await startServer()
      await use(server)
      await server.stop()
    },
    { scope: "worker" },
  ],
  emptyServer: [
    async ({}, use) => {
      const server = await startServer("--empty")
      await use(server)
      await server.stop()
    },
    { scope: "worker" },
  ],
})

export { expect } from "@playwright/test"
