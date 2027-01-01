export function statusLabel(value: string): string {
  return ({
    evaluating:'Evaluating',idle:'Idle',scaling:'Scaling',cooldown:'Cooldown',paused:'Paused',blocked:'Blocked',disabled:'Disabled',error:'Error', 'built-in': 'Included', imported: 'Imported', reachable: 'Reachable', unreachable: 'Not reachable', 'access-denied': 'Access denied', checking: 'Checking', unknown: 'Unknown', pending: 'Preparing', provisioning: 'Creating',
    'validating-deletion': 'Validating deletion', 'validating-recreation': 'Validating recreation', 'validating-retry': 'Validating retry', prechecking: 'Checking', verifying: 'Checking', validating: 'Checking', queued: 'Queued', ready: 'Ready', running: 'Running', failed: 'Failed', deleting: 'Deleting', recreating: 'Recreating', maintaining: 'Maintaining', 'maintenance-failed': 'Maintenance failed', validated: 'Validated', invalid: 'Needs review', unavailable: 'Unavailable', available: 'Available', waiting: 'Waiting',
    succeeded: 'Completed', canceled: 'Stopped', cancelled: 'Stopped',
    'recreation-failed': 'Recreation failed', 'deletion-failed': 'Deletion failed'
  } as Record<string, string>)[value.toLowerCase()] ?? value.replaceAll('-', ' ')
}

export function Status({value, title}: {value: string; title?: string}) {
  return <span className={`status ${value.toLowerCase()}${value.startsWith('validating-') ? ' prechecking' : ''}`} title={title}>{statusLabel(value)}</span>
}

