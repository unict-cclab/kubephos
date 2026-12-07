import {render} from '@testing-library/react'
import {expect, it} from 'vitest'
import {Markdown, blocks} from './Markdown'
import {visibleAnswer} from './conversation'

it('splits an answer into paragraphs, headings, lists and code', () => {
  expect(blocks('## Steps\n1. Create a cluster\n2. Run `kubectl get pods`\n\n- one\n- two\n```bash\nkubectl apply -f x.yaml\n```\nDone,\nreally.')).toEqual([
    {kind: 'heading', text: 'Steps'},
    {kind: 'list', ordered: true, items: ['Create a cluster', 'Run `kubectl get pods`']},
    {kind: 'list', ordered: false, items: ['one', 'two']},
    {kind: 'code', text: 'kubectl apply -f x.yaml'},
    {kind: 'paragraph', text: 'Done,\nreally.'},
  ])
})

it('reads tables and rules, while a row without its divider stays text', () => {
  expect(blocks('Results:\n| Configuration | p95 | Runs |\n|---|---:|:---:|\n| **HPA** | 120 ms | 3 |\n| KEDA \\| custom | 98 ms |\n---\nOnly | one row')).toEqual([
    {kind: 'paragraph', text: 'Results:'},
    {kind: 'table', header: ['Configuration', 'p95', 'Runs'], align: [undefined, 'right', 'center'], rows: [['**HPA**', '120 ms', '3'], ['KEDA | custom', '98 ms', '']]},
    {kind: 'rule'},
    {kind: 'paragraph', text: 'Only | one row'},
  ])
  const {container} = render(<Markdown text={'| A | B |\n|---|---|\n| **1** | 2 |'} />)
  expect([...container.querySelectorAll('th')].map(cell => cell.textContent)).toEqual(['A', 'B'])
  expect(container.querySelector('td strong')?.textContent).toBe('1')
})

it('renders text, never markup from the model', () => {
  const {container} = render(<Markdown text={'**Bold** and `code` <img src=x onerror="alert(1)">'} />)
  expect(container.querySelector('strong')?.textContent).toBe('Bold')
  expect(container.querySelector('code')?.textContent).toBe('code')
  expect(container.querySelector('img')).toBeNull()
  expect(container.textContent).toContain('<img src=x')
})

it('hides a reasoning model’s thinking', () => {
  expect(visibleAnswer('<think>plan</think>\nThe answer')).toEqual({text: 'The answer', thinking: false, reasoning: 'plan'})
  expect(visibleAnswer('<think>still planning')).toEqual({text: '', thinking: true, reasoning: 'still planning'})
  // With reasoning off, Qwen 3 writes an empty thought.
  expect(visibleAnswer('<think>\n\n</think>\n\nThe answer')).toEqual({text: 'The answer', thinking: false, reasoning: ''})
})
