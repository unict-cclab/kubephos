import {fireEvent, render, screen, within} from '@testing-library/react'
import {describe, expect, it} from 'vitest'
import {AutoscalerTargetEditor} from './AutoscalerTargetEditor'
import {LoadProfileEditor, LoadProfilePreview, loadProfileSteps} from './LoadProfileEditor'
import {svgToPDF} from './ResultsView'
import type {JsonSchema} from '../types'

describe('load profile preview', () => {
  it.each([900, 2700, 2460, 73])('ends the time axis and completed profile at the configured duration (%s seconds)', durationSeconds => {
    const view = render(<LoadProfilePreview steps={loadProfileSteps([{type: 'constant', durationSeconds, rps: 10}])} progressSeconds={durationSeconds} />)
    const svg = view.container.querySelector<SVGSVGElement>('svg[id]')!
    const frame = svg.querySelector('.axis')!
    const right = Number(frame.getAttribute('x')) + Number(frame.getAttribute('width'))
    const path = svg.querySelector('path')!.getAttribute('d')!
    const endpoint = path.match(/L([\d.]+) [\d.]+$/)!
    expect(Number(endpoint[1])).toBeCloseTo(right)
    expect(svg.querySelector('.load-progress-marker line')).toHaveAttribute('x1', String(right))
    const timeTicks = [...svg.querySelectorAll('text.tick[text-anchor="middle"]')]
    expect(Number(timeTicks.at(-1)!.getAttribute('x'))).toBeCloseTo(right)
    expect(timeTicks.at(-1)).toHaveTextContent((durationSeconds / 60).toLocaleString('en-US', {maximumFractionDigits: 2}))
    const positions = timeTicks.map(tick => Number(tick.getAttribute('x')))
    expect(positions.every((position, index) => index === 0 || position - positions[index - 1] >= (right - Number(frame.getAttribute('x'))) * .08)).toBe(true)
  })

  it('restores saved workload and geographic phases for editing', () => {
    const view = render(<form><LoadProfileEditor prefix="component-1" zones={['zone-a', 'zone-b']} values={{steps: [{type: 'constant', durationSeconds: 120, rps: 77}], geographicSteps: [{type: 'constant', durationSeconds: 120, weights: {'zone-a': 3, 'zone-b': 1}}]}} /></form>)

    expect(screen.getByRole('spinbutton', {name: 'Requests / second'})).toHaveValue(77)
    expect(screen.getAllByRole('spinbutton', {name: 'Duration (minutes)'})[0]).toHaveValue(2)
    expect(view.container.querySelector<HTMLInputElement>('input[name="component-1.steps"]')?.value).toContain('"rps":77')
    expect(view.container.querySelector<HTMLInputElement>('input[name="component-1.geographicSteps"]')?.value).toContain('"zone-a":3')
    const phase = screen.getByRole('combobox', {name: 'Workload phase 1 type'}).closest('.timeline-card')
    const preview = screen.getByLabelText('Input load preview')
    expect(phase).not.toBeNull()
    expect(Boolean(phase!.compareDocumentPosition(preview) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)
  })

  it('replaces a zero workload value without forcing it back while typing', () => {
    const view = render(<form><LoadProfileEditor prefix="component-1" zones={[]} values={{steps: [{type: 'constant', durationSeconds: 120, rps: 0}]}} /></form>)
    const field = screen.getByRole('spinbutton', {name: 'Requests / second'})

    fireEvent.change(field, {target: {value: ''}})
    expect(field).toHaveValue(null)
    fireEvent.change(field, {target: {value: '25'}})
    expect(field).toHaveValue(25)
    expect(view.container.querySelector<HTMLInputElement>('input[name="component-1.steps"]')?.value).toContain('"rps":25')
  })

  it('accepts valid saved phases and ignores malformed values', () => {
    const steps = loadProfileSteps([{type: 'constant', durationSeconds: 60, rps: 20}, {type: 'unknown', durationSeconds: 10}])
    expect(steps).toHaveLength(1)
    const view = render(<LoadProfilePreview steps={steps} />)
    expect(screen.getByRole('img')).toHaveAccessibleName(/lasting 1m with a peak of 20/)
    expect(screen.getByText('Input load profile')).toBeInTheDocument()
    expect(screen.getByText('Time (min)')).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'PDF'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'PNG'})).toBeInTheDocument()
    const svg = view.container.querySelector<SVGSVGElement>('svg[id]')!
    const pdf = new TextDecoder().decode(svgToPDF(svg))
    expect(pdf).toMatch(/^%PDF-1\.4/)
    expect(pdf).toContain('Requests / second')
  })
})

describe('autoscaler targets', () => {
  const replicas = {minReplicas: {type: 'integer', minimum: 1, maximum: 1000, default: 1}, maxReplicas: {type: 'integer', minimum: 1, maximum: 1000, default: 10}} as const
  const cpa: JsonSchema = {properties: {intervalSeconds: {type: 'integer', minimum: 5, maximum: 3600, default: 15}, ...replicas, parameters: {type: 'string', default: '{}'}, targetOverrides: {type: 'string'}}}
  const hpa: JsonSchema = {properties: {...replicas, cpuUtilization: {type: 'integer', title: 'Target CPU (%)', minimum: 1, maximum: 500, default: 70}, targetOverrides: {type: 'string'}}}
  const components = [{id: 'frontend', traits: ['scalable']}, {id: 'redis', traits: []}]

  it('selects scalable services by default and serializes an override', () => {
    const view = render(<form><AutoscalerTargetEditor prefix="component-7" schema={cpa} resetKey="strategy-1" defaults={{intervalSeconds: 15, minReplicas: 1, maxReplicas: 10, parameters: '{}'}} components={components} /></form>)
    expect(screen.getByText('1 / 1')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('checkbox', {name: 'Custom values'}))
    fireEvent.change(screen.getByRole('spinbutton', {name: 'Min replicas'}), {target: {value: '3'}})
    const overrides = view.container.querySelector<HTMLInputElement>('input[name="component-7.targetOverrides"]')
    expect(JSON.parse(overrides?.value ?? '{}').frontend).toEqual({intervalSeconds: 15, minReplicas: 3, maxReplicas: 10, parameters: '{}'})
  })

  it('offers the settings of the selected autoscaler as overrides', () => {
    const view = render(<form><AutoscalerTargetEditor prefix="component-2" schema={hpa} resetKey="hpa" defaults={{}} components={components} /></form>)
    fireEvent.click(screen.getByRole('checkbox', {name: 'Custom values'}))
    expect(screen.queryByRole('spinbutton', {name: 'Interval (s)'})).not.toBeInTheDocument()
    expect(screen.queryByRole('textbox', {name: 'Parameters'})).not.toBeInTheDocument()
    fireEvent.change(screen.getByRole('spinbutton', {name: 'Target CPU (%)'}), {target: {value: '50'}})
    const overrides = view.container.querySelector<HTMLInputElement>('input[name="component-2.targetOverrides"]')
    expect(JSON.parse(overrides?.value ?? '{}').frontend).toEqual({minReplicas: 1, maxReplicas: 10, cpuUtilization: 50})
  })

  it('chooses only the services of an autoscaler for the whole application', () => {
    const {targetOverrides: _, ...controller} = cpa.properties!
    const view = render(<form><AutoscalerTargetEditor prefix="component-3" schema={{properties: controller}} resetKey="controller" defaults={{}} components={components} /></form>)
    expect(screen.getByRole('checkbox', {name: 'frontend'})).toBeChecked()
    expect(screen.queryByRole('checkbox', {name: 'Custom values'})).not.toBeInTheDocument()
    expect(view.container.querySelector<HTMLInputElement>('input[name="component-3.targetOverrides"]')?.value).toBe('{}')
  })
})

it('shows the live preview beside the workload and keeps edits across tabs', () => {
  const {container} = render(<form><LoadProfileEditor prefix="load" zones={['zone-a', 'zone-b']} /></form>)
  expect(screen.queryByRole('tab', {name: 'Preview'})).not.toBeInTheDocument()
  expect(within(screen.getByRole('complementary', {name: 'Live preview'})).getByRole('img', {name: /Load profile lasting/})).toBeVisible()
  fireEvent.change(screen.getByRole('spinbutton', {name: 'Requests / second'}), {target: {value: '42'}})
  fireEvent.click(screen.getByRole('tab', {name: 'Traffic distribution'}))
  fireEvent.change(screen.getByRole('spinbutton', {name: 'zone-a'}), {target: {value: '3'}})
  fireEvent.click(screen.getByRole('tab', {name: 'Workload'}))
  expect(screen.getByRole('spinbutton', {name: 'Requests / second'})).toHaveValue(42)
  expect(JSON.parse((container.querySelector('input[name="load.steps"]') as HTMLInputElement).value)[0].rps).toBe(42)
  expect(JSON.parse((container.querySelector('input[name="load.geographicSteps"]') as HTMLInputElement).value)[0].weights['zone-a']).toBe(3)
})

it('preserves generator settings while switching between workload and generator tabs', () => {
  const {container} = render(<form><LoadProfileEditor prefix="load" zones={[]} settings={<label>Load workers<input name="workers" defaultValue="1" /></label>} /></form>)
  expect(screen.queryByRole('textbox', {name: 'Load workers'})).not.toBeInTheDocument()
  fireEvent.click(screen.getByRole('tab', {name: 'Generator'}))
  fireEvent.change(screen.getByRole('textbox', {name: 'Load workers'}), {target: {value: '3'}})
  fireEvent.click(screen.getByRole('tab', {name: 'Workload'}))
  expect(new FormData(container.querySelector('form')!).get('workers')).toBe('3')
})


it('clones workload and distribution phases without sharing editable weights',()=>{
 const {container}=render(<form><LoadProfileEditor prefix="load" zones={['a','b']} values={{steps:[{type:'constant',durationSeconds:120,rps:10}],geographicSteps:[{type:'constant',durationSeconds:120,weights:{a:3,b:1}}]}}/></form>)
 fireEvent.click(screen.getByRole('button',{name:'Clone 1'}))
 const workload=JSON.parse((container.querySelector('[name="load.steps"]') as HTMLInputElement).value)
 expect(workload).toMatchObject([{type:'constant',durationSeconds:120,rps:10},{type:'constant',durationSeconds:120,rps:10}])
 fireEvent.click(screen.getByRole('tab',{name:'Traffic distribution'}))
 fireEvent.click(screen.getByRole('button',{name:'Clone 1'}))
 const geography=JSON.parse((container.querySelector('[name="load.geographicSteps"]') as HTMLInputElement).value)
 expect(geography).toHaveLength(2)
 expect(geography[0]).toEqual(geography[1])
 fireEvent.click(screen.getByRole('tab',{name:'Phase 1'}))
 fireEvent.change(screen.getAllByRole('spinbutton',{name:'a'})[0],{target:{value:'7'}})
 fireEvent.blur(screen.getAllByRole('spinbutton',{name:'a'})[0])
 const edited=JSON.parse((container.querySelector('[name="load.geographicSteps"]') as HTMLInputElement).value)
 expect(edited[0].weights.a).toBe(7)
 expect(edited[1].weights.a).toBe(3)
})

it('edits sinusoidal minimum and maximum, validates bounds and serializes the range', () => {
 const {container}=render(<form><LoadProfileEditor prefix="load" zones={[]} /></form>)
 fireEvent.change(screen.getByRole('combobox',{name:'Workload phase 1 type'}),{target:{value:'sinusoidal'}})
 const min=screen.getByRole('spinbutton',{name:'Minimum (req/s)'})
 const max=screen.getByRole('spinbutton',{name:'Maximum (req/s)'})
 expect(min).toHaveValue(50); expect(max).toHaveValue(150)
 fireEvent.change(min,{target:{value:'0'}})
 fireEvent.change(max,{target:{value:'80'}})
 expect(container.querySelector('form')!.checkValidity()).toBe(true)
 const saved=()=>JSON.parse((container.querySelector('[name="load.steps"]') as HTMLInputElement).value)[0]
 expect(saved()).toMatchObject({minRps:0,maxRps:80})
 expect(saved()).not.toHaveProperty('baselineRps'); expect(saved()).not.toHaveProperty('amplitudeRps')
 fireEvent.change(max,{target:{value:'0'}})
 expect(max).toBeInvalid()
 fireEvent.change(max,{target:{value:'80'}})
 fireEvent.change(min,{target:{value:'-1'}})
 expect(min).toBeInvalid()
 fireEvent.change(min,{target:{value:'90'}})
 expect(max).toBeInvalid()
 fireEvent.change(min,{target:{value:'10'}})
 expect(container.querySelector('form')!.checkValidity()).toBe(true)
 expect(screen.getByRole('img',{name:/Load profile lasting/})).toBeVisible()
})

it('preserves saved legacy sinusoidal values until its range is edited', () => {
 const {container}=render(<form><LoadProfileEditor prefix="load" zones={[]} values={{steps:[{type:'sinusoidal',durationSeconds:300,baselineRps:20,amplitudeRps:40,periodSeconds:120,phaseSeconds:0}]}}/></form>)
 expect(screen.getByRole('spinbutton',{name:'Minimum (req/s)'})).toHaveValue(0)
 expect(screen.getByRole('spinbutton',{name:'Maximum (req/s)'})).toHaveValue(60)
 const saved=()=>JSON.parse((container.querySelector('[name="load.steps"]') as HTMLInputElement).value)[0]
 expect(saved()).toMatchObject({baselineRps:20,amplitudeRps:40})
 expect(saved()).not.toHaveProperty('minRps')
 fireEvent.change(screen.getByRole('spinbutton',{name:'Maximum (req/s)'}),{target:{value:'70'}})
 expect(saved()).toMatchObject({minRps:0,maxRps:70})
 expect(saved()).not.toHaveProperty('baselineRps')
})

it('preserves endpoint weights when a label changes and rejects empty distributions', () => {
  let valid = true
  const onValidityChange = (value: boolean) => {valid = value}
  const values = {steps: [{type: 'constant', durationSeconds: 120, rps: 10}], geographicSteps: [{type: 'constant', durationSeconds: 120, weights: {West: 3, East: 1}}]}
  const view = render(<LoadProfileEditor prefix="external" zones={['West', 'East']} distribution="endpoint" values={values} onValidityChange={onValidityChange} />)
  view.rerender(<LoadProfileEditor prefix="external" zones={['Primary', 'East']} distribution="endpoint" values={values} onValidityChange={onValidityChange} />)
  fireEvent.click(screen.getByRole('tab', {name: 'Traffic distribution'}))
  expect(screen.getByRole('spinbutton', {name: 'Primary'})).toHaveValue(3)
  expect(screen.getByRole('spinbutton', {name: 'East'})).toHaveValue(1)
  fireEvent.change(screen.getByRole('spinbutton', {name: 'Primary'}), {target: {value: '0'}})
  fireEvent.change(screen.getByRole('spinbutton', {name: 'East'}), {target: {value: '0'}})
  expect(valid).toBe(false)
  expect(screen.getByRole('status')).toHaveTextContent('At least one destination must have a positive weight.')
})
