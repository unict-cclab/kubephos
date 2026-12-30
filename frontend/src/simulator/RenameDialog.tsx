import {useState} from 'react'
import {FormDialog} from './FormDialog'
import {simulationTitle, type Simulation} from './model'

export function RenameDialog({simulation, rename, close}: {simulation: Simulation; rename: (name: string) => Promise<boolean>; close: () => void}) {
  const [name, setName] = useState(simulation.name)
  return <FormDialog title="Rename the simulation" action="Save" progress="Saving…" submit={() => rename(name)} close={close}>
    <label>Name<input value={name} maxLength={80} placeholder={simulationTitle({...simulation, name: ''})} onChange={event => setName(event.target.value)} /></label>
  </FormDialog>
}
