import {act, fireEvent, render, screen, within, cleanup} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import {PlacementReplay, usablePlacement} from './PlacementReplay'
import type {LoadedDataset} from '../resultsData'
import type {PlacementHistory} from '../types'
const history: PlacementHistory = {status:'available',source:'kube-state-metrics',stepSeconds:15,nodes:[{name:'node-a',cluster:'west',zone:'cloud'},{name:'node-b',cluster:'west',zone:'edge'}],snapshots:[{timestamp:'2026-11-15T10:00:00Z',observed:true,pods:[{uid:'a',name:'api-a',service:'api',node:'node-a',cluster:'west'},{uid:'b',name:'db-b',service:'db',node:'node-b',cluster:'west'}]},{timestamp:'2026-11-15T10:00:15Z',observed:false,pods:[]},{timestamp:'2026-11-15T10:00:30Z',observed:true,pods:[{uid:'c',name:'api-c',service:'api',node:'node-b',cluster:'west'}]}]}
const dataset=(id='run-a',placement: unknown=history)=>({artifact:{id},label:id,dataset:{spec:{placement}}}) as LoadedDataset
afterEach(()=>{cleanup();vi.useRealTimers()})
it('replays replacement placement and filters services without combining runs',()=>{
 render(<PlacementReplay datasets={[dataset()]}/>);
 const nodeA=screen.getByRole('heading',{name:'node-a'}).closest('article')!;
 expect(within(nodeA).getByText('api')).toBeInTheDocument()
 fireEvent.change(screen.getByLabelText('Service'),{target:{value:'api'}})
 expect(within(screen.getByRole('heading',{name:'node-b'}).closest('article')!).queryByText('db')).not.toBeInTheDocument()
 fireEvent.change(screen.getByRole('slider',{name:'Placement time'}),{target:{value:'30'}})
 const nodeB=screen.getByRole('heading',{name:'node-b'}).closest('article')!;
 expect(within(nodeB).getByText('api')).toBeInTheDocument()
 expect(within(nodeA).queryByText('api')).not.toBeInTheDocument()
 expect(screen.getByText('00:30 / 00:30')).toBeInTheDocument()
})
it('shows missing observations instead of carrying a previous placement forward',()=>{render(<PlacementReplay datasets={[dataset()]}/>);fireEvent.change(screen.getByRole('slider'),{target:{value:'15'}});expect(screen.getByText('No placement samples at this time.')).toBeInTheDocument();expect(screen.getByRole('heading',{name:'node-a'})).toBeInTheDocument();expect(screen.getAllByText('No samples')).toHaveLength(2)})
it('resets playback and filters when changing run; old artifacts stay supported',()=>{render(<PlacementReplay datasets={[dataset(),dataset('legacy',null)]}/>);fireEvent.change(screen.getByLabelText('Service'),{target:{value:'api'}});fireEvent.change(screen.getByLabelText('Placement run'),{target:{value:'legacy'}});expect(screen.getByText('Placement history is not available for this run.')).toBeInTheDocument();expect(screen.queryByRole('slider')).not.toBeInTheDocument()})
it('plays at the selected speed and stops at the end',()=>{vi.useFakeTimers();render(<PlacementReplay datasets={[dataset()]}/>);fireEvent.change(screen.getByLabelText('Playback speed'),{target:{value:'15'}});fireEvent.click(screen.getByRole('button',{name:'Play'}));act(()=>vi.advanceTimersByTime(1000));expect(screen.getByRole('slider')).toHaveValue('15');act(()=>vi.advanceTimersByTime(1000));expect(screen.getByRole('slider')).toHaveValue('30');expect(screen.getByRole('button',{name:'Play'})).toBeInTheDocument()})
it('rejects malformed and non-monotonic evidence',()=>{expect(usablePlacement({...history,snapshots:[history.snapshots[2],history.snapshots[0]]})).toBe(false);expect(usablePlacement({...history,nodes:[{name:null}]})).toBe(false)})

it('advances the seconds before the next placement snapshot and pauses without changing the recorded placement',()=>{
 vi.useFakeTimers()
 render(<PlacementReplay datasets={[dataset()]}/>)
 fireEvent.click(screen.getByRole('button',{name:'Play'}))
 act(()=>vi.advanceTimersByTime(2000))
 expect(screen.getByLabelText('Elapsed placement time (minutes:seconds)')).toHaveTextContent('00:02 / 00:30')
 expect(screen.getByText('Scheduled replicas')).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'Pause'}))
 act(()=>vi.advanceTimersByTime(3000))
 expect(screen.getByLabelText('Elapsed placement time (minutes:seconds)')).toHaveTextContent('00:02 / 00:30')
})

it('sends new pods from the scheduler to their node and removed pods back',()=>{
 const step: PlacementHistory = {...history,snapshots:[history.snapshots[0],{timestamp:'2026-11-15T10:00:15Z',observed:true,pods:[history.snapshots[0].pods[0],{uid:'c',name:'api-c',service:'api',node:'node-b',cluster:'west'}]}]}
 vi.spyOn(Element.prototype,'getBoundingClientRect').mockReturnValue({left:0,top:0,right:100,bottom:100,width:100,height:100,x:0,y:0,toJSON:()=>({})})
 const {container}=render(<PlacementReplay datasets={[dataset('run-a',step)]}/>)
 expect(container.querySelector('.placement-flight')).toBeNull()
 fireEvent.change(screen.getByRole('slider',{name:'Placement time'}),{target:{value:'15'}})
 expect(container.querySelectorAll('.placement-flight:not([data-leaving])')).toHaveLength(1)
 expect(container.querySelectorAll('.placement-flight[data-leaving]')).toHaveLength(1)
 expect(within(screen.getByRole('heading',{name:'node-b'}).closest('article')!).getByLabelText('1 replicas')).toBeInTheDocument()
 vi.restoreAllMocks()
})

it('separates the global choice of cluster from the local choice of node',()=>{
 const multi: PlacementHistory = {...history,nodes:[{name:'node-a',cluster:'west',zone:'west'},{name:'node-c',cluster:'east',zone:'east'}],snapshots:[{timestamp:'2026-11-15T10:00:00Z',observed:true,pods:[{uid:'a',name:'api-a',service:'api',node:'node-a',cluster:'west'},{uid:'b',name:'api-b',service:'api',node:'node-c',cluster:'east'},{uid:'c',name:'api-c',service:'api',node:'node-c',cluster:'east'}]}]}
 render(<PlacementReplay datasets={[dataset('run-a',multi)]}/>)
 expect(screen.getByText('Global scheduler')).toBeInTheDocument()
 expect(screen.getAllByText('Local scheduler · chooses the node')).toHaveLength(2)
 expect(within(screen.getByLabelText('Replicas in east')).getByLabelText('2 replicas in east')).toBeInTheDocument()
 expect(within(screen.getByLabelText('Replicas in west')).getByLabelText('1 replicas in west')).toBeInTheDocument()
 // The zone repeats the cluster name, so the node does not show it again.
 expect(within(screen.getByRole('heading',{name:'node-c'}).closest('article')!).queryByText('east')).not.toBeInTheDocument()
})
it('keeps a single cluster on one level',()=>{render(<PlacementReplay datasets={[dataset()]}/>);expect(screen.queryByText('Global scheduler')).not.toBeInTheDocument();expect(screen.getByText('Scheduler')).toBeInTheDocument()})
