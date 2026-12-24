import { useEffect, useState } from "react"
import { clock, clockWithSeconds, count } from "../format"
import type { Histories } from "../history"
import type { Range } from "../series"

export const rangeNames: Record<Range, string> = { "24h": "24 jam", "7d": "7 hari", "30d": "30 hari", all: "Semua" }

type Props = { ids: string[]; histories: Histories; onRange(range: Range): void }

// HistoryBar is about all charts below it.
export function HistoryBar({ ids, histories, onRange }: Props) {
  const [asked, setAsked] = useState(false)
  // To the button: the time of success, or that some failed, which is told until an
  // automatic retry succeeds.
  const [answer, setAnswer] = useState<Date | "failed" | null>(null)
  const { range, busy } = histories
  const all = ids.map(histories.of)
  const failed = all.filter((h) => h.error !== null).length
  const times = all.flatMap((h) => h.at ?? [])
  const oldest = times.length === 0 ? null : new Date(Math.min(...times.map(Number)))
  useEffect(() => {
    if (!asked || busy) return
    setAsked(false)
    setAnswer(failed > 0 ? "failed" : new Date())
  }, [asked, busy, failed])
  useEffect(() => {
    if (failed === 0) setAnswer((old) => (old === "failed" ? null : old))
  }, [failed])
  const told = answer === "failed" ? failed > 0 && `${count(failed)} riwayat gagal diperbarui.` : answer && `Selesai diperbarui pukul ${clockWithSeconds(answer)}.`
  return (
    <div className="history-bar">
      <div className="ranges" role="group" aria-label="Rentang waktu">
        {(Object.keys(rangeNames) as Range[]).map((r) => (
          <button
            key={r}
            type="button"
            aria-pressed={r === range}
            onClick={() => {
              setAnswer(null)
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
        <p role="status">{asked ? "Memperbarui grafik." : told}</p>
      </div>
    </div>
  )
}
