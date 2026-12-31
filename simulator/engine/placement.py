"""One simulation where it matters on which node, and in which cluster, a pod is: that of a scheduler or of
a descheduler, or one with many clusters.

cluster.py sees the nodes as one, which is enough for an autoscaler on one cluster. Here each pod has a node, and a node
fills up by itself: its work waits even when the others are free. The curves of the profile were measured on all the
nodes together, and no real run has calibrated what one crowded node does.

Clusters work as in a mesh: users enter evenly through the pods of the first service, and a call goes to any pod of the
called one, wherever it is. A call to another cluster takes the round trip between the two."""
import math
import sys

import numpy as np

import cluster
from cluster import HOUR, SETTLING, STEP
from deschedulers import descheduler_of
from schedulers import scheduler_of

RETRY = 15          # the HPA asks again for the pods that found no node
SLOW = 500          # milliseconds: beyond, a request is slow
KUBERNETES = {'scoring': 'LeastAllocated'}


class Pod(tuple):
    """(born, ready), as in cluster.py, with its name and its node."""

    def __new__(cls, born, ready, name, node):
        pod = super().__new__(cls, (born, ready))
        pod.name, pod.node = name, node
        return pod


class Nodes:
    """The nodes of all the clusters, as arrays. Those of a cluster are equal parts of its hardware. Without clusters,
    they are those of the profile."""

    def __init__(self, clusters, links):
        self.clusters = [item['name'] for item in clusters] or ['cluster']
        hardware = [item['hardware'] for item in clusters] or [cluster.PROFILE['hardware']]
        counts = [max(1, int(item.get('nodes') or 1)) for item in hardware]
        self.cluster = np.repeat(np.arange(len(counts)), counts)
        self.names = [f'{name}-node-{index + 1}' if clusters else f'node-{index + 1}'
                      for name, count in zip(self.clusters, counts) for index in range(count)]
        share = lambda key: np.repeat([item[key] / count for item, count in zip(hardware, counts)], counts) / sum(item[key] for item in hardware)
        self.share = share('cores')
        self.cores = cluster.NODES['cores'] * self.share
        self.reservable = cluster.NODES['reservableCores'] * self.share
        self.reservable_memory = cluster.NODES['reservableMemoryGiB'] * 1024 * share('memoryGiB')
        self.rtt = np.zeros((len(counts), len(counts)))   # milliseconds; clusters without a link are side by side
        for link in links:
            one, other = (self.clusters.index(name) for name in link['clusters'])
            self.rtt[one, other] = self.rtt[other, one] = link['rttMilliseconds']

    def by_cluster(self, pods):
        """The pods of each service in each cluster, from those on each node."""
        return np.array([pods[self.cluster == index].sum(axis=0) for index in range(len(self.clusters))])


class Network:
    """What the calls between clusters add to a request. The profile knows how many requests reach a service, not who
    calls it nor how many times: each one counts as a call from the first service, one after the other."""

    def __init__(self, app, rtt):
        self.rtt = rtt
        self.reached = np.minimum(1, cluster.column('requestShare'))
        self.first = int(np.argmax(self.reached))
        self.budget = max(1, SLOW - float(np.nansum(app['ms'][:, 0] * self.reached)))   # what a request can wait
        self.known = {}

    def cost(self, pods):
        """The milliseconds a request spends between clusters, the share of its calls that go there, and that of the
        requests which become slow for it alone. pods are those of each service in each cluster."""
        if not self.rtt.any():
            return 0.0, self.crossing(pods), 0.0
        key = pods.tobytes()   # pods change seldom
        if key not in self.known:
            if len(self.known) > 10_000:
                self.known.clear()
            self.known[key] = (self.milliseconds(pods), self.crossing(pods), self.late(pods))
        return self.known[key]

    def calls(self, pods):
        """How likely a request that enters a cluster is to call each service in each cluster."""
        calls = pods / pods.sum(axis=0) * self.reached
        calls[:, self.first] = 0
        return pods[:, self.first] / pods[:, self.first].sum(), calls

    def milliseconds(self, pods):
        enters, calls = self.calls(pods)
        return float(enters @ self.rtt @ calls.sum(axis=1))

    def crossing(self, pods):
        enters, calls = self.calls(pods)
        return float(1 - enters @ calls.sum(axis=1) / calls.sum()) if calls.sum() else 0.0

    def late(self, pods):
        enters, calls = self.calls(pods)
        limit = math.ceil(self.budget)
        late = 0.0
        for enter, trips in zip(enters, np.minimum(np.rint(self.rtt), limit).astype(int)):
            if not enter:
                continue
            waits = np.zeros(limit + 1)   # how likely each number of milliseconds is; the last one is that or more
            waits[0] = 1
            for service in np.flatnonzero(calls.any(axis=0)):
                after = waits * (1 - calls[:, service].sum())
                for trip, share in zip(trips, calls[:, service]):
                    after[trip:] += share * waits[:limit + 1 - trip]
                    after[limit] += share * waits[limit + 1 - trip:].sum()
                waits = after
            late += enter * waits[limit]
        return float(late)


class PlacedCluster(cluster.Cluster):
    def __init__(self, app, load, rng, resources, scheduler, descheduler, interval, clusters, links):
        super().__init__(app, load, rng, resources)
        self.scheduler, self.nodes = scheduler, Nodes(clusters, links)
        self.descheduler, self.interval = descheduler, interval
        self.started, self.evictions = 0, 0
        self.network = Network(app, self.nodes.rtt)
        size = len(self.nodes.names)
        self.refused = [(-RETRY, 0)] * cluster.N   # when pods of each service last found no node, and how many
        self.waits, self.late = np.zeros(size), 0.0
        # sums after the first hour, and the pods of each service on each node at the end
        self.use, self.reserved, self.apart, self.pending, self.together = np.zeros(size), np.zeros(size), 0.0, 0.0, 0.0
        self.travel = np.zeros(2)
        self.closing_pods = np.zeros((size, cluster.N))
        self.pods = [[] for _ in cluster.SERVICES]
        for k in range(cluster.N):
            self.start(k, -999.0, -999.0)
            if not self.pods[k]:
                raise ValueError(f'the scheduler found no node for the first pod of {cluster.SERVICES[k]}')

    def placed(self, only=lambda pod: True):
        """How many pods of each service are on each node."""
        pods = np.zeros((len(self.nodes.names), cluster.N))
        for k, running in enumerate(self.pods):
            for pod in running:
                if only(pod):
                    pods[pod.node, k] += 1
        return pods

    def room(self, k):
        return sys.maxsize   # start() looks at each node

    def scale(self, k, replicas):
        super().scale(k, replicas)
        self.refused[k] = (self.t, max(0, replicas - len(self.pods[k])))

    def describe(self):
        """The nodes as schedulers and deschedulers see them, by name."""
        nodes, pods = self.nodes, self.placed()
        free = nodes.reservable - pods @ self.request
        free_memory = nodes.reservable_memory - pods @ self.memory_request
        named = lambda counts: {cluster.SERVICES[i]: int(counts[i]) for i in np.flatnonzero(counts)}
        there = [named(counts) for counts in nodes.by_cluster(pods)]
        distance = [dict(zip(nodes.clusters, row.tolist())) for row in nodes.rtt]
        return {name: {'cores': float(nodes.reservable[n]), 'free_cores': float(free[n]), 'memory': float(nodes.reservable_memory[n]),
                       'free_memory': float(free_memory[n]), 'cpu_waiting': float(self.waits[n]), 'services': named(pods[n]),
                       'cluster': nodes.clusters[at], 'cluster_services': there[at], 'milliseconds_to': distance[at]}
                for n, (name, at) in enumerate(zip(nodes.names, nodes.cluster))}

    def start(self, k, born, ready):
        pod = {'service': cluster.SERVICES[k], 'cpu_request': float(self.request[k]), 'memory_request': float(self.memory_request[k])}
        fits = {name: node for name, node in self.describe().items()
                if node['free_cores'] >= pod['cpu_request'] - 1e-6 and node['free_memory'] >= pod['memory_request'] - 1e-6}
        if not fits:
            return
        name = self.scheduler.choose(pod, fits)
        if name is None:   # it leaves the pod pending
            return
        if name not in fits:
            raise ValueError(f'choose() returned a node without room for {cluster.SERVICES[k]}: {name}')
        self.started += 1
        self.pods[k].append(Pod(born, ready, f'{cluster.SERVICES[k]}-{self.started}', self.nodes.names.index(name)))

    def step(self):
        if self.descheduler and self.t and self.t % self.interval < STEP:
            self.evict()
        super().step()

    def evict(self):
        """Replaces the pods the descheduler names. The last ready pod of a service stays, as with a disruption budget."""
        running = {pod.name: (k, pod) for k, pods in enumerate(self.pods) for pod in pods}
        names = self.descheduler.evict(
            {name: {'service': cluster.SERVICES[k], 'node': self.nodes.names[pod.node], 'seconds': float(self.t - pod[0]), 'ready': pod[1] <= self.t,
                    'cpu_request': float(self.request[k]), 'memory_request': float(self.memory_request[k])} for name, (k, pod) in running.items()},
            self.describe())
        names = list(dict.fromkeys(names or []))
        for name in names:
            if name not in running:
                raise ValueError(f'evict() returned a pod that does not exist: {name}')
            k, pod = running[name]
            if not any(other is not pod and other[1] <= self.t for other in self.pods[k]):
                continue
            self.pods[k] = [other for other in self.pods[k] if other is not pod]
            self.start(k, self.t, self.t + self.boot(k, len(names)))
            self.pods[k].sort(key=lambda other: other[1])
            self.evictions += self.t >= SETTLING

    def crowd(self, used, ready, starting, outside, newborn):
        """Each node by itself. The application feels the mean of the nodes, by the work each one does."""
        nodes = self.nodes
        started = self.placed(lambda pod: pod[1] <= self.t)
        none = started.sum(axis=0) == 0
        started[:, none] = self.placed()[:, none]
        work = started @ used
        starts = np.zeros(len(work))
        for k, pods in enumerate(self.pods):
            for pod in pods:
                if self.t - pod[0] < 180:
                    starts[pod.node] += self.start_cpu(k, pod[0])
        busy = np.minimum(0.95, (work + starts + (outside + self.neighbours) * nodes.share) / nodes.cores)
        self.waits = np.array([self.queue(value, newborn) for value in busy])
        self.weights = work / work.sum()
        *travel, self.late = self.network.cost(nodes.by_cluster(started))
        if self.t >= SETTLING:
            pods = self.placed()
            several = pods.sum(axis=0) > 1
            self.use += busy
            self.reserved += pods @ self.request / nodes.reservable
            self.apart += busy.max() - busy.min()
            self.pending += sum(count for t, count in self.refused if self.t - t < RETRY)
            self.together += (pods.max(axis=0) == pods.sum(axis=0))[several].mean() if several.any() else 0
            self.travel += travel
        if self.t >= self.end - self.closing:
            self.closing_pods += self.placed()
        return float(self.weights @ busy), float(self.weights @ self.waits)

    def slowed(self, node_waiting):
        nodes = float(sum(weight * super(PlacedCluster, self).slowed(wait) for weight, wait in zip(self.weights, self.waits)))
        return 1 - (1 - nodes) * (1 - self.late)

    def placement(self):
        steps, closing, nodes = (self.end - SETTLING) / STEP, self.closing / STEP, self.nodes
        milliseconds, crossing = self.travel / steps
        return {'placement': {
            # how much more CPU the busiest node uses than the least busy one
            'imbalance': round(self.apart / steps, 4),
            'pending': round(self.pending / steps, 3),
            # pods the descheduler moved, for each hour
            'evictions': round(self.evictions / (self.end - SETTLING) * HOUR, 2),
            # services with more than one pod that would stop with one node
            'together': round(float(self.together / steps), 4),
            # what a request spends between clusters, and the share of the calls that go to another one
            'milliseconds': round(float(milliseconds), 2), 'crossing': round(float(crossing), 4),
            'nodes': [{'name': name, 'cluster': nodes.clusters[nodes.cluster[n]],
                       'use': round(float(self.use[n] / steps), 4), 'reserved': round(float(self.reserved[n] / steps), 4),
                       'pods': {service: round(float(self.closing_pods[n, k] / closing), 2) for k, service in enumerate(cluster.SERVICES)}}
                      for n, name in enumerate(nodes.names)]}}


def simulate(job, progress=lambda: None):
    descheduler = job.get('descheduler')
    return cluster.simulate(job, progress, lambda *world: PlacedCluster(
        *world, scheduler_of(job.get('scheduler') or KUBERNETES), descheduler and descheduler_of(descheduler),
        descheduler and descheduler['interval'], job.get('clusters') or [], job.get('links') or []))


if __name__ == '__main__':
    cluster.main(simulate)
