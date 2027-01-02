"""Calibration: the profile of a cluster and an application, from the real runs of both.

A run is what the metrics collector keeps for it (calibration.go), one sample every 30 seconds. The profile has the
shape of reference.json. Each number starts from the reference and the run moves it as far as its data reaches: what a
run never showed, such as nodes that fill up, stays as in the reference and is left out of the coverage, so that a
simulation can tell when it goes beyond what is known."""
import copy

import numpy as np

import cluster

STEP = 30
MIN_SAMPLES = 50         # half an hour, without its first minutes
TRUST = 20               # the reference weighs as much as 20 samples, ten minutes of a run
OLD = 4                  # samples after which a pod is no longer new: two minutes
SPREAD = 6               # samples in which a new pod uses more CPU: three minutes
SETTLED = SPREAD + 2     # samples after which its CPU is only that of its work, also in a mean of one minute
# Metrics are means over one minute: they flatten the CPU of a start, and count twice the slow requests of new pods.
START_CPU, START_SLOW = 2.5, 0.5
BLOCKS = 4               # parts of the data, each predicted from the others


class NotEnough(Exception):
    """The runs cannot calibrate anything; the message says why."""


def adapted(reference, cores, room_cores, room_memory, speed=1.0):
    """The reference on nodes of another size, whose CPU is speed times as fast."""
    profile = copy.deepcopy(reference)
    for service in profile['services'].values():   # the same work takes more or less CPU time
        service['cpuLoad'] = [value / speed for value in service['cpuLoad']]
        service['cpuPod'] /= speed
        service['cpuStart'] = [value / speed for value in service['cpuStart']]
    profile['outsideCpu'] = [value / speed for value in profile['outsideCpu']]
    size = reference['nodes']['cores'] / cores / speed   # a new pod weighs more on small or slow nodes
    profile['nodeWaiting'] = reference['nodeWaiting'][:3] + [value * size for value in reference['nodeWaiting'][3:]]
    profile['workPerNewPod'] = reference['workPerNewPod'] * size
    profile['nodes'] = {'cores': cores, 'reservableCores': room_cores, 'reservableMemoryGiB': room_memory}
    return profile


def for_hardware(reference, hardware):
    """The best guess for a cluster without runs: the reference, or another profile, on nodes of that size."""
    nodes = reference['nodes']
    cores = float(hardware['cores'])
    return adapted(reference, cores, nodes['reservableCores'] * cores / nodes['cores'],
                   nodes['reservableMemoryGiB'] * hardware['memoryGiB'] / reference['hardware']['memoryGiB'])


def numbers(values):
    return np.array([np.nan if value is None else value for value in values], float)


class Samples:
    """The good samples of the runs, as matrices of samples by services."""

    def __init__(self, runs, services):
        self.services = services
        parts = [self._run(run) for run in runs]
        for key in parts[0]:
            setattr(self, key, np.concatenate([part[key] for part in parts]))
        self.born_cpu = {}     # (service, age in samples) -> CPU above that of an old pod
        for part, run in zip(parts, runs):
            self._starts(run, part)

    def _run(self, run):
        size = len(run['rps'])
        count, cpu, waiting, request, limit = (np.zeros((size, len(self.services))) for _ in range(5))
        old, settled, work_cpu = (np.zeros((size, len(self.services))) for _ in range(3))
        born, pods, young = np.zeros(size), np.zeros(size), np.zeros((size, len(self.services)))
        app_cpu = np.zeros(size)
        for pod in run['pods']:
            first = pod['first']
            values = {key: numbers(pod[key]) for key in ('cpu', 'waiting', 'request', 'limit')}
            at = lambda key, t: values[key][t - first] if t - first < len(values[key]) and np.isfinite(values[key][t - first]) else 0
            alive = np.arange(first, min(size, first + len(values['request'])))
            if first > 1:
                born[first:first + 2] += 1
            if pod['service'] not in self.services:
                continue
            k = self.services.index(pod['service'])
            if first > 1:
                young[first:first + OLD, k] += 1
            for t in alive:
                used = values['cpu'][t - first] if t - first < len(values['cpu']) else np.nan
                pods[t] += 1
                if not np.isfinite(used):
                    continue
                app_cpu[t] += used
                if first <= 1 or (t - first) * STEP >= (pod.get('startSeconds') or STEP):
                    count[t, k] += 1   # the pods that share the work
                if first <= 1 or t - first >= OLD:
                    old[t, k] += 1
                    cpu[t, k] += used
                    waiting[t, k] += at('waiting', t)
                    request[t, k] += at('request', t)
                    limit[t, k] += at('limit', t)
                if first <= 1 or t - first >= SETTLED:
                    settled[t, k] += 1
                    work_cpu[t, k] += used
        with np.errstate(invalid='ignore', divide='ignore'):
            cpu, waiting, request, limit, work_cpu = cpu / old, waiting / old, request / old, limit / old, work_cpu / settled
        limit[~(limit > 0)] = np.inf   # a pod without a limit is never held back
        out = {'rps': numbers(run['rps']), 'slow': numbers(run['slow']), 'node_cpu': numbers(run['nodeCpu']),
               'node_waiting': numbers(run['nodeWaiting'])}
        good = np.all([np.isfinite(value) for value in out.values()], axis=0) & (np.arange(size) >= 8) & (np.arange(size) < size - 1)
        good &= out['rps'] > 1
        out.update(count=count, cpu=cpu, work_cpu=work_cpu, waiting=waiting, request=request, limit=limit, born=born, young=young, pods=pods, app_cpu=app_cpu)
        return {key: value[good] for key, value in out.items()} | {'all_cpu': cpu}

    def _starts(self, run, part):
        for pod in run['pods']:
            if pod['first'] <= 1 or pod['service'] not in self.services:
                continue
            k = self.services.index(pod['service'])
            for age, used in enumerate(numbers(pod['cpu'][:SPREAD])):
                t = pod['first'] + age
                if t < len(part['all_cpu']) and np.isfinite(used) and np.isfinite(part['all_cpu'][t, k]):
                    self.born_cpu.setdefault((k, age), []).append(used - part['all_cpu'][t, k])

    def only(self, keep):
        """The same samples, some of them."""
        out = copy.copy(self)
        for key in ('rps', 'slow', 'node_cpu', 'node_waiting', 'count', 'cpu', 'work_cpu', 'waiting', 'request', 'limit', 'born', 'young', 'pods', 'app_cpu'):
            setattr(out, key, getattr(self, key)[keep])
        return out

    def __len__(self):
        return len(self.rps)


def fit(X, y, start, positive=False):
    """Least squares from a starting point that weighs as a few samples: it decides only where the run is silent."""
    X, y, start = np.asarray(X, float), np.asarray(y, float), np.asarray(start, float)
    size = np.sqrt(TRUST) * np.maximum(np.sqrt((X ** 2).mean(axis=0)), 0.1)
    X, y = np.vstack([X, np.diag(size)]), np.concatenate([y, size * start])
    on = list(range(X.shape[1]))
    while True:
        part = np.linalg.lstsq(X[:, on], y, rcond=None)[0]
        if not positive or part.min() >= 0 or len(on) == 1:
            break
        on.pop(int(np.argmin(part)))   # a use of CPU cannot be negative
    out = np.zeros(X.shape[1])
    out[on] = np.maximum(part, 0) if positive else part
    return out


def unknown_service(reference, samples, k):
    """A starting point for a service the reference does not have: CPU proportional to the load."""
    others = list(reference['services'].values())
    used = np.nan_to_num(samples.cpu[:, k]) * samples.count[:, k]
    return {'cpuLoad': [float(used.sum() / max(samples.rps.sum() / 100, 1e-9)), 0.0], 'cpuPod': 0.002, 'cpuStart': [0.0] * SPREAD,
            'waiting': float(np.mean([service['waiting'] for service in others])), 'request': 0.1, 'memory': 64.0,
            'memoryRequest': 128.0, 'maxCores': 4, 'requestShare': 0.3, 'latency': None, 'latencyNoise': 0, 'overload': 0,
            'startSeconds': [10, 15, 20, 25, 30]}


def held_back(profile, samples):
    """The share of requests slowed by pods that are at their CPU limit, as in cluster.py."""
    top = np.minimum(samples.limit, [service['maxCores'] for service in profile['services'].values()])
    full = np.clip((np.nan_to_num(samples.cpu) / top - 0.6) / 0.4, 0, 1) ** 2
    return 1 - np.prod(1 - np.array([service['requestShare'] for service in profile['services'].values()]) * 0.8 * full, axis=1)


def overloaded(profile, samples, node_waiting):
    """The share of requests slowed by services whose pods get too many of them, as in cluster.py."""
    slow = np.zeros(len(samples))
    for k, service in enumerate(profile['services'].values()):
        used = np.nan_to_num(samples.cpu[:, k]) / (0.7 * service['request'])   # of the Deployment, not after vertical scaling
        young = samples.young[:, k]
        slow += 1.9 * service['requestShare'] * cluster.slow_share(service['overload'], used, node_waiting, young, samples.young.sum(axis=1) - young)
    return slow


def node_waiting_terms(busy, born):
    """What the waiting on the nodes depends on, one column for each number of nodeWaiting."""
    some = np.minimum(born, 25)
    return np.column_stack([np.ones(len(busy)), busy, busy ** 2, some, busy * some])


def work_of(samples, work_per_new_pod):
    """The terms of cpuLoad: the load and its square, which cost more CPU while pods start."""
    x, more = samples.rps / 100, 1 + work_per_new_pod * np.minimum(samples.born, 8)
    return x * more, x * x * more


def build(reference, runs, samples):
    """The profile the samples give."""
    nodes = runs[0]['nodes']
    cores = sum(node['cores'] for node in nodes)
    room = [max(0.5, cores - runs[0]['reserved']['cores']),
            max(0.5, sum(node['memoryGiB'] for node in nodes) - runs[0]['reserved']['memoryGiB'])]
    base = copy.deepcopy(reference)
    base['services'] = {name: base['services'].get(name) or unknown_service(reference, samples, k)
                        for k, name in enumerate(samples.services)}
    calm = samples.node_waiting < 0.4
    known = [name in reference['services'] for name in samples.services]
    speed = 1.0
    if all(known):   # the same application: how much CPU it uses at the same load tells how fast this CPU is
        load, square = work_of(samples, reference['workPerNewPod'])
        expected = sum(service['cpuLoad'][0] * load + service['cpuLoad'][1] * square + service['cpuPod'] * samples.count[:, k]
                       for k, service in enumerate(base['services'].values()))
        speed = float(expected.sum() / samples.app_cpu.sum())
    profile = adapted(base, cores, *room, speed)
    profile['hardware'] = {'nodes': len(nodes), 'cores': cores, 'memoryGiB': round(sum(node['memoryGiB'] for node in nodes), 1)}

    load, square = work_of(samples, profile['workPerNewPod'])
    for k, (name, service) in enumerate(profile['services'].items()):
        cpu, count = samples.work_cpu[:, k], samples.count[:, k]
        X = np.column_stack([load, square, count])
        ok = np.isfinite(cpu) & calm & (cpu < 0.7 * np.minimum(samples.limit[:, k], service['maxCores']))   # not held back
        if ok.sum() >= MIN_SAMPLES / 2:
            c = fit(X[ok], (cpu * count)[ok], service['cpuLoad'] + [service['cpuPod']], positive=True)
            service['cpuLoad'], service['cpuPod'] = [float(c[0]), float(c[1])], float(c[2])
        for age in range(SPREAD):
            seen = samples.born_cpu.get((k, age), [])
            mean = (sum(seen) + 5 * service['cpuStart'][age] / START_CPU) / (len(seen) + 5)
            service['cpuStart'][age] = max(0.0, float(mean)) * START_CPU
        pods = [pod for run in runs for pod in run['pods'] if pod['service'] == name]
        memory = [pod['memory'] for pod in pods if pod.get('memory')]
        for key, value in (('memory', np.median(memory) if memory else None),
                           ('request', deployed(runs, name, 'request')), ('memoryRequest', deployed(runs, name, 'memoryRequest'))):
            if value:
                service[key] = float(value)
        boots = [pod['startSeconds'] for pod in pods if pod.get('startSeconds') and 0 < pod['startSeconds'] < 300]
        if len(boots) >= 10:
            service['startSeconds'] = [int(value) for value in np.percentile(boots, range(5, 100, 5))]
        shares = [run['requestShare'][name] for run in runs if name in run.get('requestShare', {})]
        if shares and name not in reference['services']:
            service['requestShare'] = float(min(1, np.mean(shares)))

    outside = np.column_stack([np.ones(len(samples)), samples.rps, samples.pods, samples.born])
    profile['outsideCpu'] = fit(outside, samples.node_cpu - samples.app_cpu, profile['outsideCpu']).tolist()

    # how long work waits for a CPU, on the nodes and in every service
    busy = samples.node_cpu / cores
    waiting = np.maximum(samples.node_waiting, 1e-4)
    weight = np.sqrt(waiting)   # the moments of real waiting count more
    profile['nodeWaiting'] = fit(node_waiting_terms(busy, samples.born) * weight[:, None], np.log(waiting) * weight,
                                 profile['nodeWaiting']).tolist()
    seen = (samples.waiting > 1e-5) & (samples.cpu > 1e-4) & (samples.request > 0)
    t, k = np.nonzero(seen)
    if len(t):
        used = np.log(samples.cpu[t, k])
        X = np.column_stack([np.eye(len(samples.services))[k], used, busy[t], used - np.log(samples.request[t, k])])
        c = fit(X, np.log(samples.waiting[t, k]), [service['waiting'] for service in profile['services'].values()] + profile['serviceWaiting'])
        for service, value in zip(profile['services'].values(), c):
            service['waiting'] = float(value)
        profile['serviceWaiting'] = c[len(samples.services):].tolist()

    # slow requests: without those of overloaded pods, they grow with the waiting on the nodes, never the
    # other way, and with new pods
    knots, curve = np.array(reference['slow']['waiting']), np.array(reference['slow']['share'])
    steps = np.tril(np.ones((len(knots), len(knots))))
    near = np.column_stack([np.interp(samples.node_waiting, knots, row) for row in np.eye(len(knots))])
    X = np.column_stack([near @ steps, np.minimum(samples.born, 4), np.clip(samples.born - 4, 0, 20)])
    held = held_back(profile, samples)
    free = held < 0.1
    if free.sum() < MIN_SAMPLES / 2:
        free = np.ones(len(samples), bool)
    slow = 1 - (1 - np.minimum(samples.slow, 1)) / (1 - np.minimum(held, 0.9)) - overloaded(profile, samples, samples.node_waiting)
    c = fit(X[free], np.maximum(slow, 0)[free], list(np.diff(curve, prepend=0)) + [value / START_SLOW for value in reference['slow']['perNewPod']], positive=True)
    profile['slow'] = {'waiting': knots.tolist(), 'share': (steps @ c[:len(knots)]).tolist(),
                       'perNewPod': (c[len(knots):] * START_SLOW).tolist()}
    return profile


def deployed(runs, name, key):
    """What the pods of a service reserve when the application is deployed. Some calibration runs reserve less and some more
    (simulator/calibration.go), after one that changes nothing: it is the middle run, and the older one of two."""
    values = []
    for run in runs:
        pods = [pod for pod in run['pods'] if pod['service'] == name]
        early = [pod for pod in pods if pod['first'] <= 10] or pods   # before any vertical scaling
        found = [value for pod in early if (value := next(filter(None, pod[key]), None))]
        if found:
            values.append(np.median(found))
    middle = sorted(values)[(len(values) - 1) // 2:len(values) // 2 + 1]
    return next((value for value in reversed(values) if value in middle), None)


def predict(profile, samples):
    """Slow requests and use of the nodes the profile expects at the load and with the pods of the samples."""
    cores = profile['nodes']['cores']
    load, square = work_of(samples, profile['workPerNewPod'])
    app = sum(service['cpuLoad'][0] * load + service['cpuLoad'][1] * square + service['cpuPod'] * samples.count[:, k]
              for k, service in enumerate(profile['services'].values()))
    outside = np.column_stack([np.ones(len(samples)), samples.rps, samples.pods, samples.born]) @ profile['outsideCpu']
    busy = np.clip((app + np.maximum(outside, 0)) / cores, 0, 0.95)
    waiting = np.minimum(0.9, np.exp(node_waiting_terms(busy, samples.born) @ profile['nodeWaiting']))
    first, others = np.array(profile['slow']['perNewPod']) / START_SLOW
    slow = np.interp(waiting, profile['slow']['waiting'], profile['slow']['share']) + overloaded(profile, samples, waiting)
    slow = np.minimum(1, slow + first * np.minimum(samples.born, 4) + others * np.clip(samples.born - 4, 0, 20))
    return 1 - (1 - slow) * (1 - held_back(profile, samples)), busy


def check(reference, runs, samples):
    """How well the runs are predicted from their own rest: each part from a profile that never saw it."""
    slow, busy = np.zeros(len(samples)), np.zeros(len(samples))
    part = np.arange(len(samples)) * BLOCKS // len(samples)
    for block in range(BLOCKS):
        inside = part == block
        profile = build(reference, runs, samples.only(~inside))
        slow[inside], busy[inside] = predict(profile, samples.only(inside))
    windows = np.arange(len(samples)) // 10   # five minutes
    mean = lambda values: np.bincount(windows, values) / np.bincount(windows)
    real_busy = samples.node_cpu / sum(node['cores'] for node in runs[0]['nodes'])
    return {'slow': [round(float(samples.slow.mean()), 5), round(float(slow.mean()), 5)],
            'slowError': round(float(np.abs(mean(slow) - mean(samples.slow)).mean()), 5),
            'nodeUse': [round(float(real_busy.mean()), 4), round(float(busy.mean()), 4)]}


def coverage(profile, samples):
    """What the runs showed. Beyond it a simulation guesses."""
    top = lambda values, q=99: float(np.nanpercentile(values, q))
    return {'load': [round(top(samples.rps, 1), 1), round(top(samples.rps), 1)], 'nodeWaiting': round(top(samples.node_waiting), 4),
            'newPods': int(top(samples.born)),
            'podCpu': {name: round(top(samples.cpu[:, k]), 4) for k, name in enumerate(profile['services'])
                       if np.isfinite(samples.cpu[:, k]).any()}}


def calibrate(reference, runs):
    """The profile of the latest runs, newest first. Runs on other nodes than the newest say nothing about it."""
    same = lambda a, b: sorted((n['cores'], round(n['memoryGiB'])) for n in a) == sorted((n['cores'], round(n['memoryGiB'])) for n in b)
    used = [run for run in runs if run['nodes'] and same(run['nodes'], runs[0]['nodes'])]
    if not used:
        raise NotEnough('The runs do not tell on which nodes they ran.')
    seen = {pod['service'] for run in used for pod in run['pods'] if pod['service']}
    services = [name for name in reference['services'] if name in seen] + sorted(seen - set(reference['services']))
    if not services:
        raise NotEnough('The runs have no metrics of the services.')
    samples = Samples(used, services)
    if len(samples) < MIN_SAMPLES:
        raise NotEnough('The runs are too short: a calibration needs half an hour of load.')
    profile = build(reference, used, samples)
    profile['coverage'] = coverage(profile, samples)
    profile['calibration'] = {'runs': len(used), 'hours': round(len(samples) * STEP / 3600, 1), 'check': check(reference, used, samples)}
    return rounded(profile)


def rounded(value):
    if isinstance(value, dict):
        return {key: rounded(item) for key, item in value.items()}
    if isinstance(value, list):
        return [rounded(item) for item in value]
    return round(value, 6) if isinstance(value, float) else value
