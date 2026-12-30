import {useState} from 'react'
import {Choices} from './Choices'
import {ResourceTable} from './ResourceTable'
import {resourceMeasures, usualResources, type ResourcesByService, type Services} from './model'

const choices = [
  {id: 'usual', name: 'As in the real runs', description: 'What the pods had on the cluster.'},
  {id: 'recommended', name: 'Recommended', description: 'The defaults of the application.'},
  {id: 'custom', name: 'Custom', description: 'Your own, service by service.'},
] as const
type ChoiceId = typeof choices[number]['id']

const same = (one: ResourcesByService, other: ResourcesByService) => Object.keys(one).every(name => resourceMeasures.every(({key}) => one[name][key] === other[name]?.[key]))

// The CPU and memory the pods start with. Without a value they are those of the real runs.
export function ResourceFields({services, recommended, value, change}: {services: Services; recommended?: ResourcesByService; value?: ResourcesByService; change: (value?: ResourcesByService) => void}) {
  const usual = usualResources(services)
  const advised = recommended && Object.fromEntries(Object.keys(usual).map(name => [name, recommended[name] ?? usual[name]]))
  const [choice, setChoice] = useState<ChoiceId>(!value ? 'usual' : advised && same(value, advised) ? 'recommended' : 'custom')
  const choose = (id: ChoiceId) => {
    setChoice(id)
    change(id === 'usual' ? undefined : id === 'recommended' ? advised : value ?? advised ?? usual)
  }
  const short = Object.entries(value ?? {}).filter(([name, {memoryLimit}]) => memoryLimit && memoryLimit < (services[name]?.memory ?? 0)).map(([name]) => name)
  return <>
    <Choices name="CPU and memory" items={choices.filter(item => item.id !== 'recommended' || advised)} value={choice} change={choose} />
    {value && <ResourceTable value={value} change={choice === 'custom' ? change : undefined} />}
    {short.length > 0 && <p className="field-hint">In the real runs {short.join(', ')} used more memory than this limit. A real pod would be restarted; the simulation does not show it.</p>}
  </>
}
