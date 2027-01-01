import {describe, expect, it} from 'vitest'
import {explainError} from './explainError'

describe('explainError', () => {
  it.each([
    ['kubectl apply -f -: exit status 1: Unable to connect to the server: dial tcp 10.0.0.5:6443: i/o timeout', 'The cluster (10.0.0.5) does not answer'],
    ['dial tcp 192.168.0.40:22: connect: connection refused', 'The machine (192.168.0.40) refuses the connection'],
    ['The connection to the server 10.0.0.5:6443 was refused - did you specify the right host or port?', 'The cluster (10.0.0.5) refuses the connection'],
    ['Get "https://pve.lan:8006/api2/json/nodes": dial tcp 192.168.0.2:8006: connect: no route to host', 'Proxmox (192.168.0.2) cannot be reached'],
    ['dial tcp: lookup harbor.lab on 10.0.0.1:53: no such host', 'The address cannot be found'],
    ['ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey]', 'The machine refused the SSH login'],
    ['helm pull oci://registry.istio.io/charts/base: failed: response status code 401: unauthorized', 'The registry refused access'],
    ['Failed to pull image "harbor.lab/app:1": rpc error: code = NotFound desc = harbor.lab/app:1: not found', 'The image does not exist'],
    ['tls: failed to verify certificate: x509: certificate signed by unknown authority', 'The certificate is not trusted'],
    ['Error from server (Forbidden): pods is forbidden: User "kubephos" cannot create resource "pods"', 'The cluster denied this action'],
    ['write /var/lib/rancher/x: no space left on device', 'The disk is full']
  ])('explains %s', (message, title) => expect(explainError(message)?.title).toBe(title))

  it('names the cause rather than the timeout it led to', () => {
    expect(explainError('readiness timed out after 10m: context deadline exceeded: 0/3 nodes are available: 3 Insufficient memory.')?.title).toBe('Not enough free CPU or memory in the cluster')
    expect(explainError('pods "x" is forbidden: exceeded quota: compute')?.title).toBe('The namespace quota is used up')
  })

  it('says what KubePhos was doing when the message tells it', () => {
    expect(explainError('wait for Jaeger on east: kubectl wait: exit status 1: timed out waiting for the condition')).toMatchObject({title: 'This took too long', context: 'KubePhos was waiting for Jaeger on east.'})
    expect(explainError('load driver locust-0 is not ready: context deadline exceeded')?.context).toBe('Load driver locust-0 is not ready.')
    expect(explainError('kubectl get pods: exit status 1: i/o timeout')?.context).toBeUndefined()
  })

  it('admits that it does not know the cause', () => {
    expect(explainError('install the agent: exit status 7: something odd')).toMatchObject({title: 'This did not complete', context: 'KubePhos was trying to install the agent.'})
  })

  it.each([
    'Your session has expired. Sign in again.',
    'You do not have permission to perform this action.',
    'Cannot reach KubePhos. Check your connection and try again.',
    'Could not reach the service. Check the address, and that the service is running and reachable from the KubePhos server.',
    'scheduled time cannot be in the past',
    'An experiment with this name already exists.',
    'plugin output exceeds 64 MiB; for metrics, choose a coarser data resolution or a shorter run'
  ])('leaves a clear message alone: %s', message => expect(explainError(message)).toBeUndefined())
})
