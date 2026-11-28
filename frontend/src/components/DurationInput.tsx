import {useState} from 'react'
import {NumericInput} from './NumericInput'

// Older profiles can contain partial minutes. Show those in seconds without rounding.
export function DurationInput({label = 'Duration', value, onChange, allowZero = false}: {label?: string; value: number; onChange: (seconds: number) => void; allowZero?: boolean}) {
  const [unit, setUnit] = useState(value % 60 === 0 ? 60 : 1)
  return <div className="duration-input">
    <label>{label} ({unit === 60 ? 'minutes' : 'seconds'})<NumericInput value={value / unit} min={allowZero ? 0 : 1} max={86400 / unit} step={1} required onValueChange={next => onChange(next * unit)} /></label>
    <label><span className="visually-hidden">{label} unit</span><select aria-label={`${label} unit`} value={unit} onChange={event => setUnit(Number(event.target.value))}><option value={60}>Minutes</option><option value={1}>Seconds</option></select></label>
  </div>
}
