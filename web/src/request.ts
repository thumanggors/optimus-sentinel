export class ApiError extends Error {
  // The HTTP status, or 0 when the service could not be reached.
  status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = "ApiError"
    this.status = status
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
  } catch {
    throw disconnected()
  }
}

// within gives up on work after limit, even if work ignores the signal.
export function within<T>(limit: number, work: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const controller = new AbortController()
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      reject(disconnected())
      controller.abort()
    }, limit)
    void work(controller.signal)
      .then(resolve, reject)
      .finally(() => clearTimeout(timer))
  })
}

function disconnected(): ApiError {
  return new ApiError(0, "Tidak terhubung ke service Optimus Sentinel.")
}
