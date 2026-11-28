import {cleanup, fireEvent, render, screen, within} from '@testing-library/react'
import {afterEach, expect, it} from 'vitest'
import {TimeChart, type ChartPanel} from './TimeChart'

const panels: ChartPanel[] = [
  {id:'rate',title:'Request rate',unit:'requests_per_second',series:[{id:'target',label:'Offered',color:'#111',points:Array.from({length:12},(_,i)=>({t:i*15000,v:30}))},{id:'actual',label:'Achieved',color:'#123',points:Array.from({length:12},(_,i)=>({t:i*15000,v:29}))}]},
  {id:'latency',title:'Client latency',unit:'milliseconds',series:[{id:'p95',label:'P95',color:'#123',points:[{t:0,v:200},{t:15000,v:250}]}]}
]
afterEach(cleanup)
it('shows one compact metric table at a time, with short headers, units and pagination',()=>{
 render(<TimeChart panels={panels} ariaLabel="Load and latency"/>)
 fireEvent.click(screen.getByRole('button',{name:'View as table'}))
 const rate=screen.getByRole('table',{name:'Load and latency: Request rate data table'})
 expect(rate).toHaveClass('compact-data-table')
 expect(within(rate).getAllByRole('columnheader').map(cell=>cell.textContent)).toEqual(['Time','Offered','Achieved'])
 expect(within(rate).getAllByRole('row')).toHaveLength(11)
 expect(within(rate).getAllByRole('cell').map(cell=>cell.textContent)).toContain('29 req/s')
 fireEvent.click(screen.getByRole('button',{name:'Next'}))
 expect(within(rate).getAllByRole('row')).toHaveLength(3)
 fireEvent.click(within(screen.getByRole('tablist',{name:'Chart data'})).getByRole('tab',{name:'Client latency'}))
 const latency=screen.getByRole('table',{name:'Load and latency: Client latency data table'})
 expect(rate).not.toBeVisible()
 expect(within(latency).getAllByRole('columnheader').map(cell=>cell.textContent)).toEqual(['Time','P95'])
 expect(within(latency).getAllByRole('cell').map(cell=>cell.textContent)).toContain('200 ms')
 fireEvent.click(screen.getByRole('button',{name:'Hide data table'}))
 expect(screen.queryByRole('table')).not.toBeInTheDocument()
})
it('does not add another tab bar when the chart has one metric',()=>{
 render(<TimeChart panels={[panels[1]]} ariaLabel="Latency"/>)
 fireEvent.click(screen.getByRole('button',{name:'View as table'}))
 expect(screen.queryByRole('tablist',{name:'Chart data'})).not.toBeInTheDocument()
 expect(screen.getByRole('table')).toBeInTheDocument()
})
