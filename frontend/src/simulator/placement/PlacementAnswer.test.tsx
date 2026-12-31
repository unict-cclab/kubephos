import {render, screen, within} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {expect, it} from 'vitest'
import type {Trial} from '../model'
import {placementVerdict, scheduler, servicesOf, type PlacementOutcome} from './model'
import {PlacementAnswer} from './PlacementAnswer'

const outcome = (name: string, slows: number[], pods: Array<Record<string, number>>, imbalance: number): PlacementOutcome => ({
  name, trials: slows.map((slow): Trial => ({slow, cost: 10, cores: 8, memory: 16, pods: 6, born: 5})), services: [], series: {} as PlacementOutcome['series'],
  placement: {imbalance, pending: 0, evictions: 0, together: 0, milliseconds: 0, crossing: 0, nodes: pods.map((of, index) => ({name: `node-${index + 1}`, cluster: 'cluster', use: .4, reserved: .6, pods: of}))},
})
const kubernetes = outcome('Kubernetes', [.02, .02, .02], [{cart: 1, web: 2}, {cart: 1, web: 2}], .02)
const spread = outcome('Spread', [.01, .01, .01], [{cart: 1, web: 2}, {cart: 1, web: 2}], .01)
const packed = outcome('Packed', [.05, .05, .05], [{cart: 2, web: 4}, {cart: 0, web: 0}], .5)

it('judges a scheduler against that of Kubernetes', () => {
  expect(placementVerdict(scheduler, spread, kubernetes)).toMatchObject({outcome: 'better', text: '1.00% slow requests against 2.00% (Kubernetes), fewer in 3 of 3 repetitions.'})
  expect(placementVerdict(scheduler, packed, kubernetes).outcome).toBe('worse')
  expect(placementVerdict(scheduler, kubernetes, kubernetes).outcome).toBe('even')
  expect(servicesOf(packed.placement)).toEqual(['web', 'cart'])
})

it('shows where each scheduler puts the pods', async () => {
  render(<PlacementAnswer result={{load: [100], schedulers: [kubernetes, spread, packed]}} hours={2} />)
  expect(screen.getByRole('heading', {name: 'Beats the Kubernetes scheduler'})).toBeVisible()
  await userEvent.click(screen.getByRole('button', {name: 'Packed'}))
  expect(screen.getByRole('heading', {name: 'Loses against the Kubernetes scheduler'})).toBeVisible()
  const nodes = within(screen.getByRole('region', {name: 'Nodes with Packed'}))
  expect(nodes.getByRole('img', {name: '4.0 pods of web'}).querySelectorAll('.is-highlighted')).toHaveLength(4)
  await userEvent.selectOptions(screen.getByLabelText('Highlight'), 'cart')
  expect(nodes.getByRole('img', {name: '2.0 pods of cart'}).querySelectorAll('.is-highlighted')).toHaveLength(2)
  await userEvent.click(screen.getByRole('tab', {name: 'Pods by node'}))
  expect(within(screen.getByRole('table', {name: 'Pods by node'})).getByRole('row', {name: 'cart 2.0 0.0'})).toBeVisible()
})

it('groups the nodes of many clusters and tells what the network costs', () => {
  const across = (item: PlacementOutcome, milliseconds: number, crossing: number): PlacementOutcome => ({...item, placement: {...item.placement, milliseconds, crossing, nodes: item.placement.nodes.map((node, index) => ({...node, cluster: ['rome', 'milan'][index]}))}})
  const {rerender} = render(<PlacementAnswer result={{load: [100], schedulers: [across(kubernetes, 80, .5), across(packed, 0, 0)]}} hours={2} />)
  const nodes = within(screen.getByRole('region', {name: 'Nodes with Packed'}))
  expect(within(nodes.getByRole('group', {name: 'milan'})).getByText('node-2')).toBeVisible()
  expect(screen.getByText('Kubernetes: 80 ms')).toBeVisible()
  expect(screen.getByText('Kubernetes: 50%')).toBeVisible()
  rerender(<PlacementAnswer result={{load: [100], schedulers: [kubernetes, packed]}} hours={2} />)
  expect(screen.queryByText('Time between clusters')).not.toBeInTheDocument()
})

it('compares deschedulers with none, and counts what they evict', () => {
  const evicting = {...spread, name: 'Duplicates', placement: {...spread.placement, evictions: 7}}
  render(<PlacementAnswer result={{load: [100], deschedulers: [{...kubernetes, name: 'No descheduler'}, evicting]}} hours={2} />)
  expect(screen.getByRole('heading', {name: 'Better than no descheduler'})).toBeVisible()
  expect(screen.getByText('Evictions per hour').nextSibling).toHaveTextContent('7')
  expect(screen.getByText('No descheduler: 2.00%')).toBeVisible()
})
