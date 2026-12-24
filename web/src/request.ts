export class ApiError extends Error {
  // The HTTP status, or 0 when the service could not be reached.
  status: number
  // This request got no answer in time, which need not concern any other.
  timedOut: boolean

  constructor(status: number, message: string, timedOut = false) {
    super(message)
    this.name = "ApiError"
    this.status = status
    this.timedOut = timedOut
  }
}

export const usualLimit = 10_000 // milliseconds

export type Answer = { status: number; text: string }

// request sends one request and reads the whole answer. Whatever keeps it from
// getting one within limit is an ApiError with status 0.
export async function request(
  method: string,
  path: string,
  key: string | null,
  body: unknown,
  limit: number,
): Promise<Answer> {
  const headers: Record<string, string> = {}
  if (key !== null) headers["Authorization"] = `Bearer ${key}`
  if (body !== undefined) headers["Content-Type"] = "application/json"
  const init = { method, headers, body: body === undefined ? undefined : JSON.stringify(body) }
  try {
    return await within(limit, async (signal) => {
      const response = await fetch(path, { ...init, signal })
      return { status: response.status, text: await response.text() }
    })
  } catch (e) {
    throw e instanceof ApiError ? e : disconnected()
  }
}

// within gives up on work after limit, even if work ignores the signal.
export function within<T>(limit: number, work: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const controller = new AbortController()
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(disconnected(true))
      controller.abort()
    }, limit)
    void work(controller.signal)
      .then(resolve, reject)
      .finally(() => clearTimeout(timer))
  })
}

export function disconnected(timedOut = false): ApiError {
  return new ApiError(0, "Tidak terhubung ke service Optimus Sentinel.", timedOut)
}
