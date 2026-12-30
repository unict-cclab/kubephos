export interface Choice<Id extends string> {id: Id; name: string; description: string}

// Choices are options to pick one of, each with a line that explains it.
export function Choices<Id extends string>({name, items, value, change}: {name: string; items: Array<Choice<Id>>; value: Id; change: (id: Id) => void}) {
  return <div className="simulator-choices" role="radiogroup" aria-label={name}>{items.map(item => <label key={item.id}>
    <input type="radio" name={name} checked={value === item.id} onChange={() => change(item.id)} />
    <span>{item.name}<small>{item.description}</small></span>
  </label>)}</div>
}
