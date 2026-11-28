import {fireEvent, render, screen} from '@testing-library/react'
import {expect, it, vi} from 'vitest'
import {DurationInput} from './DurationInput'

it('rejects fractional, zero and negative minutes', () => {
  render(<form><DurationInput value={900} onChange={()=>{}}/></form>)
  const field=screen.getByRole('spinbutton',{name:'Duration (minutes)'}) as HTMLInputElement
  for(const value of ['1.5','0','-1']) {fireEvent.change(field,{target:{value}}); expect(field.checkValidity()).toBe(false)}
  fireEvent.change(field,{target:{value:'3'}})
  expect(field.checkValidity()).toBe(true)
})
it('preserves previously saved partial minutes as whole seconds', () => {
  const change=vi.fn()
  render(<DurationInput value={450} onChange={change}/>)
  expect(screen.getByRole('spinbutton',{name:'Duration (seconds)'})).toHaveValue(450)
  expect(change).not.toHaveBeenCalled()
  fireEvent.change(screen.getByRole('combobox',{name:'Duration unit'}),{target:{value:'60'}})
  expect((screen.getByRole('spinbutton') as HTMLInputElement).checkValidity()).toBe(false)
})
