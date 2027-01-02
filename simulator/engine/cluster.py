"""One simulation: an autoscaler against a model of a Kubernetes cluster running Online Boutique.

The numbers of the model are a profile: that of a cluster and an application, calibrated on their real runs
(calibrate.py), or reference.json. Its version changes with the meaning of the numbers: KubePhos makes the profiles of
another version again. What the model reproduces, because it decided those runs:
- nodes that fill up: beyond a point slow requests explode;
- pods that start: they use extra CPU and slow the requests down;
- the time services wait for a CPU, which follows how full the nodes are;
- services such as cartservice, which slow down when a pod gets too many requests even if CPU is not short.

The autoscaler is an HPA, or the code of a Git repository: its module kubephos_simulation is described in
simulator/README.md. server.py runs one process per simulation, with the job on standard input."""
import importlib
import json
import math
import os
import sys

import numpy as np

STEP = 5                 # seconds
HOUR, DAY = 3600, 86400
SETTLING = HOUR          # results leave out the first hour, when everything has just started
POINTS = 1500            # the most a chart gets: beyond, each one is the mean of more minutes
CPU_SAMPLES = 14         # Prometheus is late: an autoscaler sees the mean CPU of 15 to 70 seconds ago
DECISION = 2             # seconds an autoscaler takes to read the metrics and decide
BURSTS = 0.0173          # how much the share of slow calls varies from one step to the next
MODULE = 'kubephos_simulation'

with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), 'reference.json'), encoding='utf-8') as file:
    REFERENCE = json.load(file)
SERIES = ('slow', 'cores', 'memory', 'pods', 'load', 'nodeWaiting')


def use(profile):
    """The profile this process simulates."""
    global PROFILE, NODES, SERVICES, N, COVERAGE
    PROFILE, NODES, COVERAGE = profile, profile['nodes'], profile['coverage']
    SERVICES = list(profile['services'])
    N = len(SERVICES)


use(REFERENCE)


def column(name):
    return np.array([PROFILE['services'][service][name] for service in SERVICES], float)


def slow_share(overload, work, node_waiting, young, others):
    """The share of slow calls of a service that cannot take many requests per pod (overload > 0), such as cartservice.
    It grows with the work of a pod, compared with that of an HPA at 70%, on full nodes, and with the pods born in the
    last two minutes: those of the service (young) and the others. calibrate.py uses it too."""
    by_work = np.maximum(0, work - 0.4) ** 0.75 * (1 + 2 * node_waiting)
    return overload * (by_work + 0.115 * np.minimum(young, 5) + 0.026 * np.minimum(others, 25))


def application():
    """The application of the profile."""
    return {
        'cpu_load': column('cpuLoad'), 'cpu_pod': column('cpuPod'), 'cpu_start': column('cpuStart'),
        'waiting': column('waiting'), 'request': column('request'), 'memory': column('memory'),
        'memory_request': column('memoryRequest'), 'max_cores': column('maxCores'), 'boot': np.ones(N),
        'outside': np.array(PROFILE['outsideCpu']), 'overload': column('overload'),
        'ms': np.array([PROFILE['services'][service]['latency'] or [np.nan, 0] for service in SERVICES], float),   # nan: not measured
    }


def random_app(seed):
    """Another application on the same nodes, with services of other CPU, memory, requests and start times."""
    app = application()
    rng = np.random.default_rng(90_000 + seed)
    size = rng.uniform(0.5, 1.25) * np.clip(rng.lognormal(0, 0.5, N), 0.35, 2.5)
    total = app['cpu_load'].sum()
    size *= min(1, 1.35 * total / (app['cpu_load'] * size[:, None]).sum())   # it must fit on the nodes
    app['cpu_load'] = app['cpu_load'] * size[:, None]
    app['cpu_pod'] = app['cpu_pod'] * np.clip(rng.lognormal(0, 0.5, N), 0.3, 3)
    app['waiting'] = app['waiting'] + rng.normal(0, 0.6, N)
    app['request'] = rng.choice([0.05, 0.1, 0.1, 0.2, 0.3], N)
    app['cpu_start'] = app['cpu_start'][rng.permutation(N)] * rng.lognormal(0, 0.4, (N, 1))
    app['boot'] = rng.uniform(0.6, 2, N)
    app['memory'] = app['memory'] * np.clip(rng.lognormal(0, 0.6, N), 0.4, 4)
    app['memory_request'] = app['memory'] * rng.choice([1.2, 2, 3, 5], N)
    app['outside'][1] *= rng.uniform(0.6, 1.1)
    app['max_cores'] = rng.choice([0.5, 1, 1, 4], N)
    app['overload'] = (rng.random(N) < 0.25) * column('overload').max() * rng.lognormal(0, 0.7, N)   # one service in four
    app['ms'] = app['ms'] * np.column_stack([rng.lognormal(0, 0.7, N), np.ones(N)])
    return app


def shape(kind, minutes, low, high, period, spike):
    """Requests per second, minute by minute, without noise."""
    if kind == 'wave':   # it starts below its middle, as an experiment does
        return (low + high) / 2 + (high - low) / 2 * np.sin(2 * np.pi * (minutes / period - 0.175))
    if kind == 'steps':
        return np.where((minutes // (period / 2)) % 2 == 0, float(low), float(high))
    if kind == 'spikes':
        return low + (high - low) * ((minutes % period) < spike)
    if kind == 'ramp':
        return low + (high - low) * ((minutes % period) / period)
    if kind == 'steady':
        return np.full(len(minutes), float(high))
    raise ValueError(f'unknown load: {kind}')


SHAPES = ('wave', 'steps', 'spikes', 'ramp', 'steady')


def make_load(load, hours, rng):
    steps = int(hours * 3600 / STEP)
    minutes = np.arange(steps) * STEP / 60
    settings = [load[key] for key in ('low', 'high', 'period', 'spike')]
    if load['shape'] == 'mixed':   # all the others in random order, each for one period at least
        order = rng.permutation(SHAPES)
        rps = np.zeros(steps)
        piece = int(max(50, load['period']) * 60 / STEP)
        for i in range(0, steps, piece):
            rps[i:i + piece] = shape(order[(i // piece) % len(order)], minutes[i:i + piece], *settings)
    else:
        rps = shape(load['shape'], minutes, *settings)
    noise, value = np.zeros(steps), 0.0
    for i in range(steps):
        value = 0.995 * value + rng.normal(0, 0.003)
        noise[i] = value
    return np.maximum(rps * (1 + noise), 1)


def deployment(app, resources):
    """The cores and the MiB a pod of each service starts with: those of the real runs, or those asked for, in millicores
    and MiB. Without a CPU limit nothing holds a pod back; autoscalers, which need a number, read twice the request."""
    request, memory = app['request'].copy(), app['memory_request'].copy()
    held, limit, memory_limit = 3 * request, 2 * request, 2 * memory
    for k, name in enumerate(SERVICES):
        if name in resources:
            asked = resources[name]
            request[k], memory[k] = asked['cpuRequest'] / 1000, asked['memoryRequest']
            held[k] = asked['cpuLimit'] / 1000 if asked.get('cpuLimit') else np.inf
            limit[k] = held[k] if asked.get('cpuLimit') else 2 * request[k]
            memory_limit[k] = asked.get('memoryLimit') or 2 * memory[k]
    return {'request': request, 'held': held, 'limit': limit, 'memory_request': memory, 'memory_limit': memory_limit}


class Cluster:
    def __init__(self, app, load, rng, resources=None):
        self.app, self.load, self.rng = app, load, rng
        self.deployment = deployment(app, resources or {})
        self.t = 0
        self.pods = [[(-999.0, -999.0)] for _ in SERVICES]   # (born, ready) of each pod
        self.request = self.deployment['request'].copy()
        self.limit = self.deployment['held'].copy()
        self.memory_request = self.deployment['memory_request'].copy()
        self.more_cpu = np.ones(N)         # services that became heavier halfway
        self.neighbours = 0.0              # cores other workloads use on the same nodes
        self.noise_cpu, self.noise_wait, self.noise_node = np.zeros(N), np.zeros(N), 0.0
        self.noise_ms = np.zeros(N)
        self.busy = 0.0                    # how full the nodes are, from 0 to 1
        self.seen, self.log = [], np.zeros((len(load), len(SERIES) + 1))
        # Sums, since a month has half a million steps: pods, CPU request and utilization of each service at the end (the
        # last hour, or the last day when there is one), and how often, after the first hour, the load, the nodes, the new
        # pods and each service went beyond the profile.
        self.end = len(load) * STEP
        self.closing = DAY if self.end >= DAY + SETTLING else HOUR
        self.services, self.unknown = np.zeros((3, N)), np.zeros(3 + N)
        self.known_cpu = np.array([1.25 * COVERAGE['podCpu'].get(name, np.inf) + 0.02 for name in SERVICES])

    def count(self):
        return np.array([len(pods) for pods in self.pods])

    def ready(self):
        return np.array([max(1, sum(ready <= self.t for _, ready in pods)) for pods in self.pods])

    def room(self, k):
        """How many more pods fit on the nodes: the others stay out, pending."""
        count = self.count()
        cpu = NODES['reservableCores'] - float((count * self.request).sum())
        memory = NODES['reservableMemoryGiB'] * 1024 - float((count * self.memory_request).sum())
        return max(0, int(min(cpu / self.request[k], memory / self.memory_request[k]) + 1e-6))

    def start(self, k, born, ready):
        self.pods[k].append((born, ready))

    def boot(self, k, together):
        """The seconds a pod takes to start: more when many start together."""
        wait = self.app['boot'][k] * float(self.rng.choice(PROFILE['services'][SERVICES[k]]['startSeconds']))
        return max(4.0, wait * (1 + 0.01 * max(0, together - 5)))

    def start_cpu(self, k, born):
        """The CPU a pod younger than three minutes uses to start."""
        return min(self.app['cpu_start'][k][int((self.t - born) // 30)], self.limit[k])

    def crowd(self, used, ready, starting, outside, newborn):
        """How full the nodes are, from 0 to 1, and so how long everything waits for a CPU. placement.py tells the
        nodes apart here."""
        busy = min(0.95, (float((used * ready).sum()) + starting + outside + self.neighbours) / NODES['cores'])
        return busy, self.queue(busy, newborn)

    def queue(self, busy, newborn):
        a, b, b2, c, d = PROFILE['nodeWaiting']
        some = min(newborn, 25)
        return min(0.9, math.exp(a + b * busy + b2 * busy ** 2 + c * some + d * busy * some
                                 + self.noise_node * max(0.35, 1.9 - 2.8 * busy)))   # full nodes vary less

    def slowed(self, node_waiting):
        """The share of requests that full nodes slow down."""
        return float(np.interp(node_waiting, PROFILE['slow']['waiting'], PROFILE['slow']['share']))

    def placement(self):
        """Where the pods were, for placement.py: here the nodes are one."""
        return {}

    def scale(self, k, replicas):
        pods = self.pods[k]
        new = min(max(0, replicas - len(pods)), self.room(k))
        for _ in range(new):
            self.start(k, self.t, self.t + self.boot(k, new))
        pods.sort(key=lambda pod: pod[1])
        del pods[replicas:]

    def step(self):
        app, rng = self.app, self.rng
        x = self.load[min(self.t // STEP, len(self.load) - 1)] / 100
        ready, count = self.ready(), self.count()
        self.noise_cpu = 0.9 * self.noise_cpu + rng.normal(0, 0.02, N)
        self.noise_wait = 0.95 * self.noise_wait + rng.normal(0, 0.11, N)
        self.noise_node = 0.95 * self.noise_node + rng.normal(0, 0.055)

        # the CPU a pod wants, and what it gets under its limit and the threads it has. While pods
        # start, the same request costs more CPU to the others too
        newborn = sum(1 for pods in self.pods for born, _ in pods if self.t - born < 60)
        work = (app['cpu_load'][:, 0] * x + app['cpu_load'][:, 1] * x * x) * (1 + self.noise_cpu) * self.more_cpu
        work = work * (1 + PROFILE['workPerNewPod'] * min(newborn, 8))
        wanted = work / ready + app['cpu_pod']
        top = np.minimum(self.limit, app['max_cores'])
        used = np.minimum(wanted, top)

        # new pods: CPU to start
        starting = 0.0
        for k, pods in enumerate(self.pods):
            for born, _ in pods:
                if self.t - born < 180:
                    starting += self.start_cpu(k, born)

        base, per_rps, per_pod, per_newborn = app['outside']
        outside = max(0.3, base + per_rps * 100 * x + per_pod * count.sum() + per_newborn * newborn)
        busy, node_waiting = self.crowd(used, ready, starting, outside, newborn)
        self.busy = busy
        by_use, by_busy, by_request = PROFILE['serviceWaiting']
        waiting = np.exp(app['waiting'] + by_use * np.log(used) + by_busy * busy + by_request * np.log(used / self.request)
                         + 5 * np.maximum(0, np.minimum(wanted / self.limit, 1.2) - 0.5) + self.noise_wait)
        waiting = np.minimum(0.95, waiting)

        # requests over half a second: full nodes, overloaded pods, pods just born, too few pods
        slow = self.slowed(node_waiting)
        young = np.array([sum(self.t - born < 120 for born, _ in pods) for pods in self.pods])
        mean = slow_share(app['overload'], used / (0.7 * app['request']), node_waiting, young, young.sum() - young)
        slow_calls = np.zeros(N)   # they come in bursts: half a point of spread within a minute, as in the real runs
        for k in np.flatnonzero(mean):
            slow_calls[k] = min(1, rng.gamma((mean[k] / BURSTS) ** 2, BURSTS ** 2 / mean[k]))
        self.noise_ms = 0.89 * self.noise_ms + 0.456 * rng.normal(0, column('latencyNoise'))
        ms = app['ms'][:, 0] * np.exp(app['ms'][:, 1] * node_waiting + self.noise_ms * (mean == 0)) + 1234 * slow_calls
        slow += 1.9 * float((column('requestShare') * slow_calls).sum())
        first, others = PROFILE['slow']['perNewPod']
        slow += first * min(newborn, 4) + others * min(max(0, newborn - 4), 20)
        full = np.clip((np.minimum(wanted / top, 1.2) - 0.6) / 0.4, 0, 1) ** 2
        saturated = 1 - np.prod(1 - column('requestShare') * 0.8 * full)
        slow = min(1.0, 1 - (1 - min(1, slow)) * (1 - saturated))

        born_now = sum(1 for pods in self.pods for born, _ in pods if born == self.t)
        self.seen = (self.seen + [(used, waiting, ms, slow_calls)])[-24:]
        self.log[self.t // STEP] = (slow, (count * self.request).sum(), (count * self.memory_request).sum() / 1024, count.sum(),
                                    x * 100, node_waiting, born_now)
        if self.t >= self.end - self.closing:
            self.services += (count, self.request, used / self.request)
        if self.t >= SETTLING:
            low, high = COVERAGE['load']
            self.unknown += (x * 100 > 1.1 * high or x * 100 < 0.5 * low, node_waiting > 1.1 * COVERAGE['nodeWaiting'] + 0.03,
                             newborn > 1.25 * COVERAGE['newPods'] + 2, *(used > self.known_cpu))
        self.t += STEP

    def read(self, oldest, newest):
        """CPU and waiting of a pod, the milliseconds of a request and the share of slow calls, as metrics show them, a
        little late."""
        past = self.seen[-oldest:-newest] or self.seen
        return [np.mean([seen[i] for seen in past], axis=0) for i in range(4)]


class HPA:
    """The Kubernetes HPA: a CPU target, a tolerance of 10%, scale down to the highest wish of the last 5 minutes."""

    def __init__(self, settings):
        self.target = settings['cpuUtilization'] / 100
        self.minimum, self.maximum = settings['minReplicas'], settings['maxReplicas']
        self.wishes = [[] for _ in SERVICES]

    def act(self, cluster):
        if cluster.t % 15:
            return
        cpu = cluster.read(9, 3)[0]
        ready, count = cluster.ready(), cluster.count()
        for k in range(N):
            now = int(count[k])
            ratio = cpu[k] / cluster.request[k] / self.target
            wish = now if abs(ratio - 1) <= 0.1 else math.ceil(ready[k] * ratio)
            wish = max(self.minimum, min(self.maximum, wish, max(2 * now, now + 4)))
            self.wishes[k] = [(t, w) for t, w in self.wishes[k] if cluster.t - t < 300] + [(cluster.t, wish)]
            if wish < now:
                wish = min(now, max(w for _, w in self.wishes[k]))
            if wish != now:
                cluster.scale(k, wish)


class RepositoryAutoscaler:
    """An autoscaler of a Git repository: calls decide() of its module and applies the answer."""

    def __init__(self, folder, interval, hpa):
        sys.dont_write_bytecode = True
        sys.path.insert(0, folder)
        module = importlib.import_module(MODULE)
        self.decide = module.decide
        self.warmup = getattr(module, 'WARMUP_SECONDS', 0)                 # meanwhile the HPA scales
        self.wait_for_pods = getattr(module, 'WAIT_FOR_PODS_SECONDS', 0)   # after scaling up, before deciding again
        self.interval, self.next = interval, interval
        self.hpa = hpa

    def act(self, cluster):
        warming = cluster.t < self.warmup
        if warming:
            self.hpa.act(cluster)
        if cluster.t < self.next:
            return
        app, deployed = cluster.app, cluster.deployment
        cpu, waiting, ms, slow = cluster.read(CPU_SAMPLES, 3)
        slow_calls = slow * column('requestShare') * cluster.load[min(cluster.t // STEP, len(cluster.load) - 1)]
        ready, count = cluster.ready(), cluster.count()
        memory = app['memory'] * (1 + 0.05 * cluster.rng.random(N))
        services = {name: {
            'replicas': int(ready[k]), 'cpu': float(cpu[k]), 'cpu_waiting': float(waiting[k]),
            'latency': None if np.isnan(ms[k]) else float(ms[k]),
            'slow_calls': None if np.isnan(ms[k]) else float(slow_calls[k]),
            'cpu_request': float(deployed['request'][k]), 'cpu_limit': float(deployed['limit'][k]),
            'memory': float(memory[k]), 'memory_request': float(deployed['memory_request'][k]),
            'memory_limit': float(deployed['memory_limit'][k])} for k, name in enumerate(SERVICES)}
        node = {'free_cores': max(0.0, NODES['reservableCores'] - float((count * cluster.request).sum()))}
        answer = self.decide(services, node, cluster.t)
        if not isinstance(answer, dict):
            raise TypeError('decide() must return a dictionary of services')

        wait = 0
        for k, name in enumerate(SERVICES):
            choice = {key: positive(value, key, name) for key, value in (answer.get(name) or {}).items()}
            cluster.limit[k] = choice.get('cpu_limit', cluster.limit[k])
            cluster.request[k] = choice.get('cpu_request', cluster.request[k])
            cluster.memory_request[k] = choice.get('memory_request', cluster.memory_request[k])
            if warming or 'replicas' not in choice:
                continue
            replicas, now = max(1, int(choice['replicas'])), len(cluster.pods[k])
            if replicas != now:
                cluster.scale(k, replicas)
            if replicas > now:
                wait = max(wait, max(pod[1] for pod in cluster.pods[k]) - cluster.t)
        self.next = cluster.t + self.interval + DECISION + min(self.wait_for_pods, wait)


def positive(value, key, service):
    if key not in ('replicas', 'cpu_request', 'cpu_limit', 'memory_request'):
        raise ValueError(f'decide() returned an unknown setting for {service}: {key}')
    if not isinstance(value, (int, float, np.number)) or not math.isfinite(value) or value < 0 or (value == 0 and key != 'replicas'):
        raise ValueError(f'decide() returned an invalid {key} for {service}')
    return value


def simulate(job, progress=lambda: None, world=Cluster):
    """The result of a job. It calls progress at every simulated hour. world makes the cluster."""
    if job.get('profile'):
        use(job['profile'])
    seed = job['seed']
    rng = np.random.default_rng(seed)
    np.random.seed(seed + 7)   # the choices of an autoscaler that explores
    app = application() if job.get('app') is None else random_app(job['app'])
    end = int(job['hours'] * 3600)
    resources = job.get('resources') if job.get('app') is None else None   # an invented application has its own
    cluster = world(app, make_load(job['load'], job['hours'], rng), rng, resources)
    if 'folder' in job:
        autoscaler = RepositoryAutoscaler(job['folder'], job['interval'], HPA(job['hpa']))
    else:
        autoscaler = HPA(job['hpa'])
    change_at = (SETTLING + end) / 2 if job.get('appChanges') else float('inf')

    cluster.step()
    while cluster.t < end:
        if cluster.t % HOUR == 0:
            progress()
        if cluster.t >= change_at:   # a new version of the application: four services use 60% more CPU
            cluster.more_cpu[np.random.default_rng(seed + 99).permutation(N)[:4]] = 1.6
            change_at = float('inf')
        if job.get('sharedNodes'):   # other workloads on the same nodes, which come and go every 40 minutes
            cluster.neighbours = 2.0 if (cluster.t // 2400 + seed) % 2 else 0.0
        autoscaler.act(cluster)
        cluster.step()

    log = cluster.log
    after = log[(SETTLING + 300) // STEP:]
    each = next(minutes for minutes in (1, 2, 5, 10, 15, 30, 60) if end / 60 / minutes <= POINTS)
    steps = each * 60 // STEP
    points = log[:len(log) // steps * steps].reshape(-1, steps, log.shape[1]).mean(axis=1)
    result = {name: round(float(after[:, i].mean()), 5) for i, name in enumerate(SERIES)}
    result['cost'] = round(result['cores'] + result['memory'] / 8, 4)   # cloud prices: 1 core costs as much as 8 GiB
    result['born'] = round(float(after[:, 6].sum() / (len(after) * STEP / 3600)), 2)
    result['pointMinutes'] = each
    result['series'] = {name: np.round(points[:, i], 4).tolist() for i, name in enumerate(SERIES)}
    pods, request, utilization = cluster.services * STEP / cluster.closing
    result['services'] = [{'pods': round(float(pods[k]), 2), 'cpuRequest': round(float(request[k]), 4),
                           'utilization': round(float(utilization[k]), 3)} for k in range(N)]
    # the share of time spent where no run has been: there the model guesses
    unknown = cluster.unknown * STEP / (end - SETTLING)
    result['unknown'] = {'load': float(unknown[0]), 'nodes': float(unknown[1]), 'newPods': float(unknown[2]),
                         'services': {name: float(share) for name, share in zip(SERVICES, unknown[3:]) if share > 0}}
    return {**result, **cluster.placement()}


def main(simulate):
    """Runs the job on standard input."""
    output, sys.stdout = sys.stdout, sys.stderr   # what the autoscaler prints is not the result
    job = json.load(sys.stdin)

    def progress():   # a byte an hour: server.py looks at the size
        with open(job['progress'], 'ab') as file:
            file.write(b'.')

    json.dump(simulate(job, progress), output, allow_nan=False)


if __name__ == '__main__':
    main(simulate)
