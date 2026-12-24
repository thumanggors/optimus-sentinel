import type { DriveStatus } from "../api"
import { count, statusText } from "../format"

// The scores at which the status changes, see statusFor in internal/scoring.
const limits = [40, 65, 85]

const centre = 100
const sweep = 270 // degrees, open at the bottom

function at(score: number, radius: number): [number, number] {
  const angle = ((135 + (score / 100) * sweep) * Math.PI) / 180
  return [centre + radius * Math.cos(angle), centre + radius * Math.sin(angle)]
}

function arc(radius: number): string {
  return `M${at(0, radius)}A${radius} ${radius} 0 1 1 ${at(100, radius)}`
}

// Gauge is the dial of one score. Its number is text, so that it grows with the
// text size of the reader.
export function Gauge({ score, status }: { score: number | null; status: DriveStatus }) {
  return (
    <div className="gauge">
      <svg viewBox="0 8 200 152" aria-hidden="true">
        <path className="track" d={arc(76)} />
        {score !== null && (
          <>
            <path className={`value status-${status}`} d={arc(76)} pathLength={100} strokeDasharray={`${score} 200`} />
            {limits.map((limit) => {
              const [x, y] = at(limit, 95)
              return (
                <g key={limit}>
                  <path className="limit" d={`M${at(limit, 83)}L${at(limit, 88)}`} />
                  <text x={x} y={y}>
                    {limit}
                  </text>
                </g>
              )
            })}
          </>
        )}
      </svg>
      {score === null ? (
        <p className="gauge-none">{statusText("unknown")}</p>
      ) : (
        <p className="gauge-score">
          <strong>{count(score)}</strong> <span>dari 100</span>
        </p>
      )}
    </div>
  )
}
