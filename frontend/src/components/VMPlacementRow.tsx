import {ValidatedInput} from './ValidatedInput'

// The Proxmox server of a VM and, when its disk does not stay with the template's, its storage.
export function VMPlacementRow({name, label = name, nodeLabel = `${name} · Proxmox server`, node, storage, emptyStorage = 'As the template', nodeRequired = true, onNode, onStorage}: {name: string; label?: string; nodeLabel?: string; node: string; storage: string; emptyStorage?: string; nodeRequired?: boolean; onNode: (value: string) => void; onStorage: (value: string) => void}) {
  return <div className="vm-placement-row" role="group" aria-label={label}><span>{label}</span>
    <ValidatedInput aria-label={nodeLabel} value={node} onChange={event => onNode(event.target.value)} pattern="[A-Za-z0-9._-]{1,64}" maxLength={64} placeholder={nodeRequired ? 'pve' : 'Unchanged'} required={nodeRequired} />
    <ValidatedInput aria-label={nodeLabel.replace('Proxmox server', 'Disk storage')} value={storage} onChange={event => onStorage(event.target.value)} pattern="[A-Za-z][A-Za-z0-9._-]{0,63}" maxLength={64} placeholder={emptyStorage} />
  </div>
}

export function VMPlacementHeader() {
  return <div className="vm-placement-columns" aria-hidden="true"><span>Node</span><span>Proxmox server</span><span>Disk storage</span></div>
}

// Only the named VMs that exist, without the blanks: the others keep the template's storage.
export function chosenStorages(names: string[], storages: Record<string, string>) {
  return Object.fromEntries(names.filter(name => storages[name]?.trim()).map(name => [name, storages[name].trim()]))
}
