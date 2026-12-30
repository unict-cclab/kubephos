import {resourceMeasures, type Resources, type ResourcesByService} from './model'

// Without change it is only to read. The first row sets every service at once.
export function ResourceTable({value, change}: {value: ResourcesByService; change?: (value: ResourcesByService) => void}) {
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
