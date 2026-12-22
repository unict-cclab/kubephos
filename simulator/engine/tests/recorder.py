"""For the tests: a made-up cluster, and a run on it as the metrics collector would keep it: means
over one minute, every 30 seconds."""
import math

import numpy as np

import calibrate
import cluster

PLAN = [('constant', 0, 0, 4), ('ramp', 0, 1, 8), ('constant', 1, 1, 4), ('constant', 0, 0, 6), ('constant', 1, 1, 4),
        ('constant', 0, 0, 6), ('constant', 1, 1, 4), ('constant', 0, 0, 4)]


def plan_load(low, high):
    """The load of a calibration run (simulator/calibration.go)."""
    pieces = [np.linspace(a, b, minutes * 12, endpoint=False) for _, a, b, minutes in PLAN]
    return low + (high - low) * np.concatenate(pieces)


def world(cores=24, memory=48, speed=0.7, crowding=1.15):
    """A cluster that is not the reference: other nodes, a slower CPU, and nodes that suffer sooner."""
    truth = calibrate.adapted(cluster.REFERENCE, cores, cores * 0.9, memory * 0.9, speed)
    truth['nodeWaiting'][1] *= crowding
    truth['coverage'] = {'load': [0, 1e9], 'nodeWaiting': 9, 'newPods': 999, 'podCpu': {}}
    return truth


def record(truth, load, seed=1, hpa=None, nodes=2):
    cluster.use(truth)
    try:
        return _record(truth, load, seed, hpa or {'cpuUtilization': 70, 'minReplicas': 1, 'maxReplicas': 10}, nodes)
    finally:
        cluster.use(cluster.REFERENCE)


def _record(truth, load, seed, hpa, nodes):
    rng = np.random.default_rng(seed)
    sim, scaler = cluster.Cluster(cluster.application(), load, rng), cluster.HPA(hpa)
    pods, rows = {}, []
    a, b, c, d = truth['nodeWaiting']
    for step in range(len(load)):
        if step:
            scaler.act(sim)
        alive = [(k, pod) for k, group in enumerate(sim.pods) for pod in group]
        newborn = min(25, sum(1 for _, pod in alive if sim.t - pod[0] < 60))
        t = sim.t
        sim.step()
        used, waiting = sim.seen[-1]
        busy = (math.log(sim.log[-1][5]) - a - c * newborn - sim.noise_node) / (b + d * newborn)
        rows.append((sim.log[-1][4], sim.log[-1][0], busy * truth['nodes']['cores'], sim.log[-1][5]))
        for k, pod in alive:
            age = t - pod[0]
            extra = sim.app['cpu_start'][k][int(age // 30)] if age < 180 else 0
            seen = pods.setdefault((k, id(pod)), (k, pod, {}))[2]
            seen[step] = (used[k] + min(extra, sim.limit[k]) if pod[1] <= t else min(extra, sim.limit[k]), waiting[k])
    ticks = range(0, len(rows), 6)
    minute = lambda values: float(np.mean(values)) if len(values) else None
    rows = np.array(rows)
    series = [[minute(rows[max(0, i - 11):i + 1, column]) for i in ticks] for column in range(4)]
    out = []
    for k, pod, seen in pods.values():
        steps = sorted(seen)
        indexes = [n for n, i in enumerate(ticks) if steps[0] <= i <= steps[-1]]
        if not indexes:
            continue
        part = lambda column: [minute([seen[j][column] for j in range(max(0, ticks[n] - 11), ticks[n] + 1) if j in seen]) for n in indexes]
        out.append({'service': cluster.SERVICES[k], 'first': indexes[0], 'cpu': part(0), 'waiting': part(1),
                    'request': [float(sim.app['request'][k])] * len(indexes), 'limit': [float(sim.limit[k])] * len(indexes), 'memoryRequest': [float(sim.app['memory_request'][k])] * len(indexes),
                    'memory': float(sim.app['memory'][k]), 'startSeconds': pod[1] - pod[0] if pod[0] >= 0 else None})
    size = truth['nodes']
    return {'nodes': [{'cores': size['cores'] / nodes, 'memoryGiB': 24.0}] * nodes, 'reserved': {'cores': size['cores'] - size['reservableCores'], 'memoryGiB': 48 - size['reservableMemoryGiB']},
            'rps': series[0], 'slow': series[1], 'nodeCpu': series[2], 'nodeWaiting': series[3], 'requestShare': {}, 'pods': out}
