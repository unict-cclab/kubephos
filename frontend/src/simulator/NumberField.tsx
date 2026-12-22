export function NumberField({label, value, min, max, change}: {label: string; value: number; min: number; max: number; change: (value: number) => void}) {
  return <label>{label}<input type="number" step={1} min={min} max={max} required value={value || ''} onChange={event => change(Number(event.target.value))} /></label>
}
