import { useEffect, useState } from "react"
import { clock, clockWithSeconds, count } from "../format"
import type { Histories } from "../history"
import type { Range } from "../series"

export const rangeNames: Record<Range, string> = { "24h": "24 jam", "7d": "7 hari", "30d": "30 hari", all: "Semua" }

type Props = { ids: string[]; histories: Histories; onRange(range: Range): void }

// HistoryBar is about all charts below it.
export function HistoryBar({ ids, histories, onRange }: Props) {
  const [asked, setAsked] = useState(false)
  const [answer, setAnswer] = useState("") // to the button; automatic updates are not told
  const { range, busy } = histories
  const all = ids.map(histories.of)
  const failed = all.filter((h) => h.error !== null).length
  const times = all.flatMap((h) => h.at ?? [])
  const oldest = times.length === 0 ? null : new Date(Math.min(...times.map(Number)))
  useEffect(() => {
    if (!asked || busy) return
    setAsked(false)
    setAnswer(failed > 0 ? `${count(failed)} riwayat gagal diperbarui.` : `Selesai diperbarui pukul ${clockWithSeconds(new Date())}.`)
  }, [asked, busy, failed])
  return (
    <div className="history-bar">
      <div className="ranges" role="group" aria-label="Rentang waktu">
        {(Object.keys(rangeNames) as Range[]).map((r) => (
          <button
            key={r}
            type="button"
            aria-pressed={r === range}
            onClick={() => {
              setAnswer("")
              onRange(r)
            }}
          >
            {rangeNames[r]}
          </button>
        ))}
      </div>
      <button
        type="button"
        aria-disabled={busy}
        onClick={() => {
          if (busy) return
          setAsked(true)
          histories.reload()
        }}
      >
        Perbarui grafik
      </button>
      <div className="dim">
        {oldest && <p>Grafik dari {clock(oldest, new Date())}, diperbarui tiap 5 menit.</p>}
        <p role="status">{asked ? "Memperbarui grafik." : answer}</p>
      </div>
    </div>
  )
}
