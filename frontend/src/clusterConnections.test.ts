import {describe, expect, it} from 'vitest'
import {clusterConnectionNames} from './clusterConnections'
import type {Connection, ManagedResource} from './types'

const connections = [{id: 'minis', name: 'Minis Cluster'}, {id: 'polo', name: 'Polo Cluster'}] as Connection[]
const cluster = (spec: Record<string, unknown>, connectionId = 'minis') => ({connectionId, spec}) as unknown as ManagedResource

describe('cluster connections', () => {
  it('names every connection a multi cluster environment runs on, once', () => {
    expect(clusterConnectionNames(cluster({mode: 'multi', members: [{connectionId: 'minis'}, {}, {connectionId: 'polo'}]}), connections)).toBe('Minis Cluster, Polo Cluster')
  })
  it('keeps a single cluster and an environment on one connection as before', () => {
    expect(clusterConnectionNames(cluster({}), connections)).toBe('Minis Cluster')
    expect(clusterConnectionNames(cluster({mode: 'multi', members: [{connectionId: 'minis'}, {connectionId: 'minis'}]}), connections)).toBe('Minis Cluster')
    expect(clusterConnectionNames(cluster({}, ''), connections)).toBe('—')
  })
})
