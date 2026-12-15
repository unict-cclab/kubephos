import {scoreTier} from './performance'

// A 270° dial with the score of the cluster from 1 to 100 and its tier.
const radius = 52, circumference = 2 * Math.PI * radius, arc = circumference * 270 / 360

export function ScoreGauge({score, reference, label = 'Cluster'}: {score: number; reference: string; label?: string}) {
  const filled = arc * Math.min(100, Math.max(0, score)) / 100
  return <figure className="score-gauge" aria-label={`${label} score ${score} of 100, ${scoreTier(score)}`} title={reference}>
    <svg viewBox="0 0 128 128" aria-hidden="true">
      <circle className="score-gauge-track" cx="64" cy="64" r={radius} strokeDasharray={`${arc} ${circumference}`} transform="rotate(135 64 64)" />
      <circle className="score-gauge-value" cx="64" cy="64" r={radius} strokeDasharray={`${filled} ${circumference}`} transform="rotate(135 64 64)" />
    </svg>
    <figcaption aria-hidden="true"><strong>{score}</strong><span>/ 100</span><em>{scoreTier(score)}</em></figcaption>
  </figure>
}
