import type { ReactNode } from "react"
import type { ApiError } from "../api"
import { clock } from "../format"
import type { Poll } from "../poll"

type Props<T> = {
  poll: Poll<T>
  loading: string
  // What to show instead of the content when there is nothing in it yet.
  empty?: (data: T) => ReactNode | null
  // false when the page already says that its data is old.
  notice?: boolean
  children: (data: T) => ReactNode
}

// StateView shows what a poll has: that it is loading, has failed, or is empty, or
// its content. Content stays when a later poll fails, with a notice of its age.
export function StateView<T>({ poll, loading, empty, notice = true, children }: Props<T>) {
  const { data, error, at, reload } = poll
  if (data === null) {
    return (
      <div className="state" role="status">
        {error === null ? <p>{loading}</p> : <Failure error={error} reload={reload} />}
      </div>
    )
  }
  return (
    <>
      <div role="status">
        {error !== null && notice && <p className="notice">{oldData(error, clock(at!, new Date()))}</p>}
      </div>
      {empty?.(data) ?? children(data)}
    </>
  )
}

const ended = "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."

function Failure({ error, reload }: { error: ApiError; reload(): void }) {
  if (error.status === 401) return <p>{ended}</p> // asking again would not help
  return (
    <>
      <p>{error.message}</p>
      {error.status === 0 && <p className="dim">Pastikan service berjalan. Halaman ini mencoba lagi setiap menit.</p>}
      <button type="button" onClick={reload}>
        Coba lagi
      </button>
    </>
  )
}

function oldData(error: ApiError, time: string): string {
  switch (error.status) {
    case 0:
      return `Tidak terhubung ke service, data terakhir dari ${time}`
    case 401:
      return `${ended} Data terakhir dari ${time}.`
  }
  return `Data tidak bisa diperbarui (${error.message.replace(/\.$/, "")}), data terakhir dari ${time}`
}
