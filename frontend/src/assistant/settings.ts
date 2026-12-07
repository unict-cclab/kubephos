// What the Angelo settings exchange with KubePhos (internal/api/assistant*.go).

export const settingsPath = '/administration/assistant'
export const accessPath = `${settingsPath}/access`

type AssistantStatus = 'disconnected' | 'disabled' | 'preparing' | 'failed' | 'connected'

// progress is how far a running step got, as its plugin last reported.
interface ServerStep {title: string; status: string; progress?: {percent: number; detail: string}}

export interface AIServer {
  id: string
  name: string
  address: string
  node: string
  cores: number
  memoryMiB: number
  diskGiB: number
  status: AssistantStatus
  error?: string
  steps: ServerStep[]
}

export interface AssistantState {
  configured: boolean
  status: AssistantStatus
  model?: string
  enabled: boolean
  baseUrl?: string
  hasApiKey?: boolean
  server?: AIServer
}

// Who may chat with Angelo besides the administrators, who always may: everyone, or the
// users in userIds.
export interface AssistantAccess {everyone: boolean; userIds: string[]}

export interface Capacity {cores: number; memoryMiB: number; diskGiB: number}
export interface Size {id: string; name: string; capacity: Capacity}
interface CatalogModel {id: string; name: string; description: string; sizeBytes: number; quality: number; minimum: Capacity; recommended: Capacity}
export interface Assessment {model: CatalogModel; fit: 'recommended' | 'slow' | 'unavailable'; reasons?: string[]; recommended: boolean}

export const gib = (mib: number) => `${Number.isInteger(mib / 1024) ? mib / 1024 : (mib / 1024).toFixed(1)} GiB`
export const gigabytes = (bytes: number) => `${(bytes / 1e9).toFixed(1)} GB`
