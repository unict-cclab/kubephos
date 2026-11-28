import {fireEvent, render, screen, within} from '@testing-library/react'
import {expect, it} from 'vitest'
import {PaginatedTable} from './PaginatedTable'

it('pages rows, preserves edits and selections, and resets when the filtered rows change', () => {
  const table = (count: number) => <form><PaginatedTable aria-label="Resources"><thead><tr><th>Name</th><th>Selected</th></tr></thead><tbody>{Array.from({length:count},(_,index)=><tr key={index}><td><input aria-label={`Name ${index}`} defaultValue={`Resource ${index}`}/></td><td><input type="checkbox" aria-label={`Select ${index}`}/></td></tr>)}</tbody></PaginatedTable></form>
  const {rerender,container}=render(table(23))
  expect(within(screen.getByRole('table')).getAllByRole('row')).toHaveLength(11)
  fireEvent.change(screen.getByLabelText('Name 0'),{target:{value:'Edited'}})
  fireEvent.click(screen.getByLabelText('Select 0'))
  fireEvent.click(screen.getByRole('button',{name:'Next'}))
  expect(screen.getByRole('status')).toHaveTextContent('11–20 of 23')
  expect(screen.queryByLabelText('Name 0')).not.toBeVisible()
  expect(new FormData(container.querySelector('form')!).getAll('name')).toEqual([])
  fireEvent.click(screen.getByRole('button',{name:'Previous'}))
  expect(screen.getByLabelText('Name 0')).toHaveValue('Edited')
  expect(screen.getByLabelText('Select 0')).toBeChecked()
  fireEvent.click(screen.getByRole('button',{name:'Next'}))
  rerender(table(3))
  expect(screen.getByLabelText('Name 0')).toBeVisible()
  expect(screen.queryByRole('navigation',{name:'Resources pagination'})).not.toBeInTheDocument()
})

it('keeps hidden fields in submissions and exposes invalid fields on their page', () => {
  const {container}=render(<form><PaginatedTable><tbody>{Array.from({length:12},(_,index)=><tr key={index}><td><input aria-label={`Value ${index}`} name={`value-${index}`} defaultValue={String(index)} required/></td></tr>)}</tbody></PaginatedTable></form>)
  expect(new FormData(container.querySelector('form')!).get('value-11')).toBe('11')
  const field=screen.getByLabelText('Value 11')
  fireEvent.invalid(field)
  expect(field).toBeVisible()
  fireEvent.change(screen.getByRole('combobox',{name:'Rows per page'}),{target:{value:'25'}})
  expect(screen.getByRole('status')).toHaveTextContent('1–12 of 12')
})
