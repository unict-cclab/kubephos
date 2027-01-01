export interface Explanation {
  title: string
  // What KubePhos was doing, when the message says it.
  context?: string
  hint: string
}

// Texts of the programs KubePhos uses (kubectl, Helm, SSH, Git, Proxmox…) and what they
// mean. The first match wins: causes come before their consequences, such as a timeout.
// A rule needs wording that only those programs use: KubePhos's own messages stay as they are.
const causes: Array<[RegExp, string, string]> = [
  [/no space left on device|disk ?pressure|insufficient ephemeral-storage/i, 'The disk is full', 'Free some space or enlarge the disk, then retry.'],
  [/exceeded quota/i, 'The namespace quota is used up', 'Raise the quota or remove what is no longer needed.'],
  [/\binsufficient (cpu|memory)\b/i, 'Not enough free CPU or memory in the cluster', 'Lower the requests of the pods, or give the nodes more resources.'],
  [/OOMKilled|out of memory|cannot allocate memory/i, 'A program ran out of memory', 'Raise its memory limit, or the memory of the machine.'],
  [/unbound immediate PersistentVolumeClaims|no persistent volumes available/i, 'The storage is not available', 'Check that the cluster has a working storage class.'],
  [/untolerated taint|didn't match Pod's node affinity|didn't satisfy existing pods anti-affinity/i, 'No node accepts the pod', 'Check its node placement, and the taints of the nodes.'],
  [/toomanyrequests|pull rate limit/i, 'The registry limits downloads for now', 'Wait a while and retry, or use an account with a higher limit.'],
  [/pull access denied|requested access to the resource is denied|failed to authorize|(?:pull|registry|chart|manifest|helm)[^\n]{0,300}\b(?:401|unauthorized|authentication required)\b/i, 'The registry refused access', 'Check the address of the image or chart, and the registry credentials.'],
  [/manifest unknown|(?:ErrImagePull|ImagePullBackOff|failed to pull)[^]*not found/i, 'The image does not exist', 'Check its name and tag.'],
  [/ErrImagePull|ImagePullBackOff|failed to pull (?:and unpack )?image/i, 'The nodes cannot download the image', 'Check that they can reach the registry.'],
  [/certificate has expired or is not yet valid/i, 'A certificate has expired, or a clock is wrong', 'Check the date and time of the machines, then renew the certificate.'],
  [/x509:|certificate verify failed|certificate signed by unknown authority/i, 'The certificate is not trusted', 'Check the address, and add the right certificate authority.'],
  [/host key (?:mismatch|verification failed)|knownhosts: key/i, 'The machine is not the one KubePhos knows', 'This is normal if it was rebuilt. If it was not, find out why before going on.'],
  [/ssh: unable to authenticate|permission denied \(publickey/i, 'The machine refused the SSH login', 'Check the username and the key or password.'],
  [/violates PodSecurity/i, 'The security policy of the cluster blocked the pod', 'The namespace does not allow the permissions the pod asks for.'],
  [/is forbidden: User|Error from server \(Forbidden\)/i, 'The cluster denied this action', 'The account KubePhos uses on the cluster lacks a permission.'],
  [/must be logged in to the server|Error from server \(Unauthorized\)/i, 'The cluster credentials are no longer valid', 'Update the credentials of the cluster.'],
  [/failed calling webhook/i, 'A component of the cluster is not ready yet', 'Wait a minute and retry.'],
  [/admission webhook \S+ denied/i, 'A rule of the cluster rejected the change', 'The technical details name the rule.'],
  [/no matches for kind|server doesn't have a resource type/i, 'The cluster lacks a component', 'Install or update the cluster components this step needs.'],
  [/CrashLoopBackOff/i, 'A program keeps stopping as soon as it starts', 'Its logs say why.'],
  [/\(AlreadyExists\)|cannot re-use a name that is still in use/i, 'This name is already in use', 'Remove the old resource or choose another name.'],
  [/is being terminated/i, 'The previous environment is still being removed', 'Wait a minute and retry.'],
  [/object has been modified/i, 'Something else changed the same resource', 'Retry.'],
  [/VM is locked|can't lock file/i, 'Proxmox is busy with this VM', 'Wait for its current task to end, then retry.'],
  [/Authentication failed for '|could not read Username|repository '[^']*' not found/i, 'The Git repository cannot be read', 'Check its address and the access token.'],
  [/etcdserver: |server is currently unable to handle the request|\(ServiceUnavailable\)/i, 'The cluster is overloaded or restarting', 'Wait a few minutes and retry.'],
  [/no such host|could not resolve host|temporary failure in name resolution/i, 'The address cannot be found', 'Check its spelling, and the DNS of the machine.'],
  [/connection refused|connection to the server \S+ was refused/i, '{service} refuses the connection', 'The machine answers, but the service is not running. If it is starting, wait a minute and retry.'],
  [/no route to host|network is unreachable/i, '{service} cannot be reached', 'Check that the machine is on, and that the network and firewall allow the connection.'],
  [/i\/o timeout|TLS handshake timeout|dial tcp[^\n]*(?:deadline exceeded|timed out)|Unable to connect to the server/i, '{service} does not answer', 'Check that the machine is on and not overloaded, then retry.'],
  [/connection reset by peer|unexpected EOF|broken pipe|client connection lost/i, 'The connection dropped', 'This is usually temporary. Retry.'],
  [/context deadline exceeded|timed out waiting for the condition|exceeded its progress deadline/i, 'This took too long', 'The logs show what it was waiting for.'],
  [/context canceled/i, 'This was interrupted', 'It stopped before the end. Retry.']
]

// Output no rule knows, recognizable as written by a program.
const technical = /exit status \d|exited with code \d|Error from server|rpc error:|goroutine \d|^panic:|Traceback \(most recent/im

const services: Record<string, string> = {22: 'The machine', 53: 'The DNS server', 2049: 'The NFS server', 6443: 'The cluster', 8006: 'Proxmox'}
const address = /((?:\d{1,3}\.){3}\d{1,3}|[a-z0-9][\w-]*(?:\.[\w-]+)+):(\d{2,5})\b/i

function service(message: string) {
  const [, host, port] = address.exec(message.slice(Math.max(0, message.search(/dial (?:tcp|udp)/)))) ?? []
  return host ? `${services[port] ?? 'The service'} (${host})` : 'The service'
}

const action = /^(?:apply|check|collect|create|deploy|inspect|install|list|move|prepare|push|read|remove|reset|resolve|restore|save|start|stop|store|switch|synchronize|uninstall|validate|verify)\b/
const raw = /[{}"\n\\]|kubectl|helm |skopeo|https?\b|dial |ssh|error|exit status|context |command/i

// KubePhos puts what it was doing before the cause: "wait for Jaeger: kubectl get …".
function contextOf(message: string) {
  const lead = message.split(': ', 1)[0].trim()
  if (lead.length === message.trim().length || lead.length < 8 || lead.length > 120 || raw.test(lead)) return undefined
  if (lead.startsWith('wait for ')) return `KubePhos was waiting for ${lead.slice(9)}.`
  return action.test(lead) ? `KubePhos was trying to ${lead}.` : `${lead[0].toUpperCase()}${lead.slice(1)}.`
}

// Undefined when the message needs no explanation. An unknown cause is never guessed.
export function explainError(message: string): Explanation | undefined {
  const cause = causes.find(([pattern]) => pattern.test(message))
  if (cause) return {title: cause[1].replace('{service}', () => service(message)), context: contextOf(message), hint: cause[2]}
  if (technical.test(message)) return {title: 'This did not complete', context: contextOf(message), hint: 'KubePhos does not recognize the cause. The technical details have the full message.'}
  return undefined
}
