import {useState} from 'react'
import {resourceMeasures, usualResources, type Resources, type Services} from './model'

type Table = Record<string, Resources>
const choices = [
  {id: 'usual', name: 'As in the real runs', description: 'What the pods had on the cluster.'},
  {id: 'recommended', name: 'Recommended', description: 'The defaults of the application.'},
  {id: 'custom', name: 'Custom', description: 'Your own, service by service.'},
] as const
type Choice = typeof choices[number]['id']

const same = (one: Table, other: Table) => Object.keys(one).every(name => resourceMeasures.every(({key}) => one[name][key] === other[name]?.[key]))

// The CPU and memory the pods start with. Without a value they are those of the real runs.
export function ResourceFields({services, recommended, value, change}: {services: Services; recommended?: Table; value?: Table; change: (value?: Table) => void}) {
  const usual = usualResources(services)
  const advised = recommended && Object.fromEntries(Object.keys(usual).map(name => [name, recommended[name] ?? usual[name]]))
  const [choice, setChoice] = useState<Choice>(!value ? 'usual' : advised && same(value, advised) ? 'recommended' : 'custom')
  const choose = (id: Choice) => {
    setChoice(id)
    change(id === 'usual' ? undefined : id === 'recommended' ? advised : value ?? advised ?? usual)
  }
  const short = Object.entries(value ?? {}).filter(([name, {memoryLimit}]) => memoryLimit && memoryLimit < (services[name]?.memory ?? 0)).map(([name]) => name)
  return <>
    <div className="simulator-choices">{choices.filter(item => item.id !== 'recommended' || advised).map(item => <label key={item.id}>
      <input type="radio" name="resources" checked={choice === item.id} onChange={() => choose(item.id)} />
      <span>{item.name}<small>{item.description}</small></span>
    </label>)}</div>
    {value && <ResourceTable value={value} change={choice === 'custom' ? change : undefined} />}
    {short.length > 0 && <p className="field-hint">In the real runs {short.join(', ')} used more memory than this limit. A real pod would be restarted; the simulation does not show it.</p>}
  </>
}

// Without change it is only to read. The first row sets every service at once.
function ResourceTable({value, change}: {value: Table; change?: (value: Table) => void}) {
  const names = Object.keys(value)
  const set = (services: string[], key: keyof Resources, amount: number) => change!({...value, ...Object.fromEntries(services.map(name => [name, {...value[name], [key]: amount || undefined}]))})
  const cell = (label: string, services: string[], amount?: number) => ({key, name, limitOf}: typeof resourceMeasures[number]) => <td key={key}>{change
    ? <input type="number" aria-label={`${name} of ${label}`} min={limitOf ? Math.max(1, ...services.map(service => value[service][limitOf] || 1)) : 1} step={1} required={!limitOf && services.length === 1}
      placeholder={limitOf && services.length === 1 ? 'None' : ''} value={amount ?? ''} onChange={event => set(services, key, Number(event.target.value))} />
    : amount ?? '—'}</td>
  const shared = (key: keyof Resources) => names.every(name => value[name][key] === value[names[0]][key]) ? value[names[0]][key] : undefined
  return <div className="performance-table-wrap simulator-resources"><table className="performance-table" aria-label="Resources of a pod">
    <thead><tr><th scope="col">Service</th>{resourceMeasures.map(({key, name, unit}) => <th scope="col" key={key}>{name} <small>{unit}</small></th>)}</tr></thead>
    <tbody>
      {change && names.length > 1 && <tr><th scope="row">All services</th>{resourceMeasures.map(measure => cell('all services', names, shared(measure.key))(measure))}</tr>}
      {names.map(name => <tr key={name}><th scope="row">{name}</th>{resourceMeasures.map(measure => cell(name, [name], value[name][measure.key])(measure))}</tr>)}
    </tbody>
  </table></div>
}
