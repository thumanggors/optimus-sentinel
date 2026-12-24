import { type ReactNode, useEffect, useState } from "react"
import type { ApiError } from "../api"
import { clock, clockWithSeconds } from "../format"
import type { Poll } from "../poll"

type Props<T> = {
  poll: Poll<T>
  loading: string
  // What to show instead of the content when there is nothing in it yet.
  empty?: (data: T) => ReactNode | null
  // false when the page already says so.
  notice?: boolean
  children: (data: T) => ReactNode
}

// StateView shows what a poll has: that it is loading, has failed, or is empty, or
// its content. Content stays when a later poll fails, with a notice of its age.
export function StateView<T>({ poll, loading, empty, notice = true, children }: Props<T>) {
  const { data, error, at, reload } = poll
  if (data === null) {
    return error === null ? <Loading text={loading} /> : <Failure error={error} reload={reload} />
  }
  return (
    <>
      <div className="notices" role="status">
        {error !== null && notice && <p className="notice">{oldData(error, clock(at!, new Date()))}</p>}
      </div>
      {empty?.(data) ?? children(data)}
    </>
  )
}

const ended = "Sesi berakhir. Buka lagi lewat aplikasi Optimus Sentinel, atau jalankan sentinel open."

export function failureText(error: ApiError): string {
  return error.status === 401 ? ended : error.message
}

// savingFailure is failureText for a request that may have been carried out all the
// same when there was no answer.
export function savingFailure(error: ApiError): string {
  return error.status === 0
    ? "Service tidak menjawab, jadi belum pasti pengaturan tersimpan. Periksa lagi setelah service terhubung."
    : failureText(error)
}

export function Loading({ text }: { text: string }) {
  return (
    <div className="state">
      <div role="status">
        <p>{text}</p>
      </div>
    </div>
  )
}

function Failure({ error, reload }: { error: ApiError; reload(): void }) {
  const [asked, setAsked] = useState(false)
  const [failedAgain, setFailedAgain] = useState<Date | null>(null)
  useEffect(() => {
    if (!asked) return // only an answer to the button is told, not each poll
    setAsked(false)
    setFailedAgain(new Date())
    // Each failure is another error.
  }, [error])

  // Asking again would not help without a session.
  const canRetry = error.status !== 401
  const retry = () => {
    if (asked) return
    setAsked(true)
    reload()
  }
  return (
    <div className="state">
      <div role="status">
        <p>{failureText(error)}</p>
        {error.status === 0 && <p className="dim">Pastikan service berjalan. Halaman ini mencoba lagi setiap menit.</p>}
        {asked && <p>Mencoba lagi.</p>}
        {canRetry && !asked && failedAgain && <p>Masih gagal, dicoba pukul {clockWithSeconds(failedAgain)}.</p>}
      </div>
      {canRetry && (
        // Not disabled, which would take the focus away.
        <button type="button" aria-disabled={asked} onClick={retry}>
          Coba lagi
        </button>
      )}
    </div>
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
