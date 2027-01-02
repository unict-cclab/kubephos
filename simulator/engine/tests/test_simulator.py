"""Run in the simulator image, or wherever its requirements are installed: python -m unittest."""
import copy
import http.client
import json
import os
import socket
import tempfile
import threading
import time
import unittest

import numpy as np

import calibrate
import cluster
import deschedulers
import placement
import server
from tests import recorder

WAVE = {'shape': 'wave', 'low': 100, 'high': 270, 'period': 20, 'spike': 8}
HPA = {'cpuUtilization': 70, 'minReplicas': 1, 'maxReplicas': 10}
FIXED = '''
import os
WARMUP_SECONDS = 3600
def decide(services, node, seconds):
    print('what an autoscaler prints is not its result')
    assert os.environ['KUBEPHOS_INTERVAL_SECONDS'] == '30' and os.environ['PODS'] and node['free_cores'] >= 0
    assert set(os.environ['KUBEPHOS_TARGETS'].split(',')) == set(services)
    assert services['frontend']['latency'] is None and services['cartservice']['latency'] > 0
    assert services['frontend']['slow_calls'] is None and services['currencyservice']['slow_calls'] == 0
    assert services['cartservice']['slow_calls'] >= 0
    if seconds < WARMUP_SECONDS:
        return {}
    return {name: {'replicas': int(os.environ['PODS']), 'cpu_request': 0.2} for name in services}
'''


def code(source, **environment):
    return {'name': 'mine', 'files': {'kubephos_simulation.py': source}, 'interval': 30, 'environment': environment}


def request(*autoscalers, **conditions):
    return {'load': WAVE, 'hours': 1, 'trials': 2, 'hpa': HPA, **conditions,
            'autoscalers': [{'name': 'HPA', 'hpa': HPA}, *autoscalers]}


class ClusterTests(unittest.TestCase):
    def test_every_load_and_condition_gives_a_repeatable_result(self):
        for load in [{**WAVE, 'shape': shape} for shape in (*cluster.SHAPES, 'mixed')]:
            job = {'seed': 1, 'hours': 1.5, 'load': load, 'hpa': HPA, 'app': 2, 'appChanges': True, 'sharedNodes': True}
            first = cluster.simulate(job)
            self.assertEqual(first, cluster.simulate(job), load)
            self.assertTrue(0 < first['slow'] < 1 and first['pods'] >= cluster.N and len(first['series']['slow']) == 90, load)

    def test_an_hpa_keeps_its_bounds_and_follows_its_target(self):
        few, many = (cluster.simulate({'seed': 1, 'hours': 2, 'load': WAVE, 'hpa': {**HPA, 'cpuUtilization': target}})
                     for target in (90, 40))
        self.assertLess(few['pods'], many['pods'])
        fixed = cluster.simulate({'seed': 1, 'hours': 2, 'load': WAVE, 'hpa': {**HPA, 'minReplicas': 2, 'maxReplicas': 2}})
        self.assertEqual({service['pods'] for service in fixed['services']}, {2})

    def test_pods_start_with_the_resources_asked_for(self):
        run = lambda **resources: cluster.simulate({'seed': 1, 'hours': 2, 'load': WAVE, 'hpa': HPA, 'resources': resources})
        asked = {'cpuRequest': 200, 'cpuLimit': 400, 'memoryRequest': 256}
        usual, bigger = run(), run(frontend=asked, unknown=asked)
        self.assertEqual([service['cpuRequest'] for service in bigger['services'][:2]], [0.2, usual['services'][1]['cpuRequest']])
        self.assertLess(bigger['services'][0]['pods'], usual['services'][0]['pods'])
        tight = run(**{name: {'cpuRequest': 100, 'cpuLimit': 100, 'memoryRequest': 64} for name in cluster.SERVICES})
        free = run(**{name: {'cpuRequest': 100, 'memoryRequest': 64} for name in cluster.SERVICES})
        self.assertGreater(tight['slow'], free['slow'])
        start = cluster.deployment(cluster.application(), {'frontend': {'cpuRequest': 50, 'memoryRequest': 32, 'memoryLimit': 48}})
        self.assertEqual([float(start[key][0]) for key in ('request', 'held', 'limit', 'memory_request', 'memory_limit')], [.05, np.inf, .1, 32, 48])

    def test_an_invalid_decision_is_refused(self):
        for key, value in (('replicas', -1), ('cpu_request', float('nan')), ('cpu_limit', '1'), ('speed', 1)):
            with self.assertRaises(ValueError):
                cluster.positive(value, key, 'frontend')

    def test_the_numbers_are_those_of_the_validated_model(self):
        result = cluster.simulate({'seed': 100, 'hours': 4, 'load': WAVE, 'hpa': HPA})
        self.assertEqual((result['slow'], result['cost']), (0.01203, 5.2382))

    def test_long_simulations_have_fewer_points_and_close_with_a_day(self):
        cluster_of = lambda hours: cluster.Cluster(cluster.application(), np.zeros(hours * 720), np.random.default_rng(1))
        self.assertEqual([cluster_of(hours).closing for hours in (3, 24, 25, 721)], [3600, 3600, 86400, 86400])
        hours = []
        result = cluster.simulate({'seed': 1, 'hours': 49, 'load': {**WAVE, 'period': 1440}, 'hpa': HPA}, lambda: hours.append(1))
        self.assertEqual((result['pointMinutes'], len(result['series']['load'])), (2, 49 * 30))
        self.assertAlmostEqual(float(np.mean(result['series']['pods'][30:])), result['pods'], delta=.2)
        self.assertAlmostEqual(sum(service['pods'] for service in result['services']), np.mean(result['series']['pods'][-720:]), delta=.1)
        self.assertEqual(len(hours), 48)

    def test_too_many_requests_for_a_pod_of_cartservice_slow_it_down(self):
        cart = cluster.SERVICES.index('cartservice')

        def steady(pods):
            sim = cluster.Cluster(cluster.application(), np.full(360, 250.0), np.random.default_rng(1))
            for k in range(cluster.N):
                sim.scale(k, pods if k == cart else 10)
            latency, slow_calls = [], []
            while sim.t < 1800:
                sim.step()
                latency.append(sim.seen[-1][2][cart])
                slow_calls.append(sim.seen[-1][3][cart])
            return np.mean(latency[120:]), np.mean(slow_calls[120:]), np.mean([row[0] for row in sim.log[120:]])

        for few, some, many in zip(*(steady(pods) for pods in (2, 3, 4))):
            self.assertTrue(few > some > many, (few, some, many))

    def test_a_load_keeps_its_range_and_its_period(self):
        minutes = np.arange(0, 120, .5)
        for shape in ('wave', 'steps', 'spikes', 'ramp'):
            rps = cluster.shape(shape, minutes, 40, 400, 30, 5)
            self.assertAlmostEqual(rps.min(), 40, delta=6, msg=shape)
            self.assertAlmostEqual(rps.max(), 400, delta=7, msg=shape)
            np.testing.assert_allclose(rps[:60], rps[60:120], atol=1e-6)
        self.assertEqual(np.sum(cluster.shape('spikes', minutes, 40, 400, 30, 5) == 400), 4 * 10)

    def test_a_simulation_tells_when_it_goes_beyond_its_data(self):
        job = {'seed': 1, 'hours': 2, 'hpa': HPA}
        self.assertEqual(cluster.simulate({**job, 'load': WAVE})['unknown'], {'load': 0, 'nodes': 0, 'newPods': 0, 'services': {}})
        self.assertGreater(cluster.simulate({**job, 'load': {**WAVE, 'high': 500}})['unknown']['load'], .3)


class SchedulerTests(unittest.TestCase):
    JOB = {'seed': 1, 'hours': 2, 'load': WAVE, 'hpa': HPA}
    FIRST = "def choose(pod, nodes):\n    assert nodes['node-1']['free_cores'] >= pod['cpu_request']\n    return 'node-1'"

    def run_with(self, scoring, **changes):
        return placement.simulate({**self.JOB, **changes, 'scheduler': {'scoring': scoring}})

    def test_spread_pods_wait_less_than_those_packed_on_a_node(self):
        spread, packed = self.run_with('LeastAllocated'), self.run_with('MostAllocated')
        self.assertEqual(spread, self.run_with('LeastAllocated'))
        self.assertLess(spread['placement']['imbalance'], .1)
        self.assertLessEqual(spread['placement']['imbalance'], packed['placement']['imbalance'])
        for run in (spread, packed):
            on_nodes = sum(sum(node['pods'].values()) for node in run['placement']['nodes'])
            self.assertAlmostEqual(on_nodes, sum(service['pods'] for service in run['services']), delta=.1)
            self.assertTrue(all(0 < node['use'] < 1 and 0 < node['reserved'] <= 1.01 for node in run['placement']['nodes']))

    def test_even_nodes_give_about_the_result_of_the_model_without_them(self):
        one, nodes = cluster.simulate(self.JOB), self.run_with('LeastAllocated')
        self.assertNotIn('placement', one)
        self.assertLess(abs(nodes['slow'] - one['slow']), .01)
        self.assertLess(abs(nodes['pods'] / one['pods'] - 1), .05)

    def test_a_repository_scheduler_runs_beside_that_of_kubernetes(self):
        asked = request()
        del asked['autoscalers']
        result = server.simulate({**asked, 'schedulers': [{'name': 'Kubernetes', 'scoring': 'LeastAllocated'}, {'name': 'mine', 'files': {'kubephos_scheduling.py': self.FIRST}}]}, lambda *_: None)
        kubernetes, mine = result['schedulers']
        self.assertGreater(mine['placement']['imbalance'], kubernetes['placement']['imbalance'] + .1)
        self.assertGreater(np.mean([trial['slow'] for trial in mine['trials']]), np.mean([trial['slow'] for trial in kubernetes['trials']]))
        self.assertGreater(mine['placement']['together'], .9)

    def test_a_node_that_does_not_exist_is_refused(self):
        asked = {**request(), 'schedulers': [{'name': 'mine', 'files': {'kubephos_scheduling.py': "def choose(pod, nodes): return 'moon'"}}]}
        with self.assertRaisesRegex(server.Failure, 'without room'):
            server.simulate(asked, lambda *_: None)


class DeschedulerTests(unittest.TestCase):
    LOW = {'LowNodeUtilization': {'thresholds': {'cpu': 20}, 'targetThresholds': {'cpu': 40}}}

    @staticmethod
    def nodes(**reserved):
        return {name: {'cluster': 'one', 'cores': 10, 'free_cores': 10 - cores, 'memory': 100, 'free_memory': 50} for name, cores in reserved.items()}

    @staticmethod
    def pods(*placed):
        return {f'{service}-{index}': {'service': service, 'node': node, 'cpu_request': 1, 'memory_request': 1} for index, (service, node) in enumerate(placed)}

    def test_the_plugins_of_kubernetes_choose_what_to_evict(self):
        evict = lambda plugins, *args: deschedulers.KubernetesDescheduler(plugins).evict(*args)
        crowded = self.pods(*[('web', 'a')] * 4, ('cart', 'a'))
        self.assertEqual(evict({'RemoveDuplicates': None}, crowded, self.nodes(a=5, b=0)), ['web-2', 'web-3'])
        self.assertEqual(evict(self.LOW, crowded, self.nodes(a=5, b=0)), ['web-0'])       # down to 40%
        self.assertEqual(evict(self.LOW, crowded, self.nodes(a=5, b=3)), [])              # no node is below 20%
        self.assertEqual(evict({**self.LOW, 'RemoveDuplicates': {}}, crowded, self.nodes(a=5, b=0)), ['web-2', 'web-3', 'web-0'])
        with self.assertRaisesRegex(ValueError, 'does not have the descheduler plugin PodLifeTime'):
            deschedulers.KubernetesDescheduler({'PodLifeTime': {}})

    def test_a_descheduler_evens_out_the_nodes_a_scheduler_filled(self):
        job = {**SchedulerTests.JOB, 'scheduler': {'scoring': 'LeastAllocated'}}
        first = placement.scheduler_of
        placement.scheduler_of = lambda _: Uneven()
        try:
            alone = placement.simulate(job)['placement']
            helped = placement.simulate({**job, 'descheduler': {'plugins': {'RemoveDuplicates': {}}, 'interval': 60}})['placement']
        finally:
            placement.scheduler_of = first
        self.assertEqual(alone['evictions'], 0)
        self.assertGreater(helped['evictions'], 0)
        self.assertLess(helped['together'], alone['together'])

    def test_a_repository_descheduler_is_compared_with_none(self):
        code = "def evict(pods, nodes):\n    return [name for name, pod in pods.items() if pod['seconds'] > 1800][:1]"
        asked = {**request(), 'deschedulers': [{'name': 'None'}, {'name': 'mine', 'files': {'kubephos_descheduling.py': code}, 'interval': 300}]}
        none, mine = server.simulate(asked, lambda *_: None)['deschedulers']
        self.assertEqual(none['placement']['evictions'], 0)
        self.assertGreater(mine['placement']['evictions'], 5)
        self.assertGreater(np.mean([trial['born'] for trial in mine['trials']]), np.mean([trial['born'] for trial in none['trials']]))
        asked['deschedulers'][1]['files'] = {'kubephos_descheduling.py': "def evict(pods, nodes): return ['ghost']"}
        with self.assertRaisesRegex(server.Failure, 'does not exist: ghost'):
            server.simulate(asked, lambda *_: None)


class Uneven:
    """A scheduler that prefers the first node, two times out of three."""

    def __init__(self):
        self.nodes = []

    def choose(self, pod, nodes):
        self.nodes.append(1)
        return min(nodes) if len(self.nodes) % 3 else max(nodes)


def many(rtt, *sizes):
    return {'clusters': [{'name': name, 'hardware': {'nodes': nodes, 'cores': 8 * nodes, 'memoryGiB': 16 * nodes}} for name, nodes in zip(('rome', 'milan'), sizes)],
            'links': [{'clusters': ['rome', 'milan'], 'rttMilliseconds': rtt}]}


class ClustersTests(unittest.TestCase):
    NEAR = """def choose(pod, nodes):
    return max(nodes, key=lambda n: (nodes[n]['cluster'] == 'rome', nodes[n]['free_cores'], -nodes[n]['milliseconds_to']['milan']))"""

    def run_with(self, rtt, *sizes, **changes):
        return server.simulate({**request(), **many(rtt, *sizes), **changes}, lambda *_: None)

    def test_the_hpa_runs_on_many_clusters_and_pays_the_distance(self):
        near, far = (self.run_with(rtt, 1, 1)['autoscalers'][0] for rtt in (0, 200))
        self.assertEqual({node['cluster'] for node in near['placement']['nodes']}, {'rome', 'milan'})
        self.assertEqual(near['placement']['milliseconds'], 0)
        self.assertAlmostEqual(near['placement']['crossing'], .5, delta=.1)
        self.assertGreater(far['placement']['milliseconds'], 100)
        self.assertGreater(np.mean([trial['slow'] for trial in far['trials']]), np.mean([trial['slow'] for trial in near['trials']]) + .05)

    def test_a_scheduler_that_keeps_the_calls_in_a_cluster_wins_on_a_slow_link(self):
        result = self.run_with(250, 2, 1, schedulers=[{'name': 'Kubernetes', 'scoring': 'LeastAllocated'}, {'name': 'near', 'files': {'kubephos_scheduling.py': self.NEAR}}])
        kubernetes, near = result['schedulers']
        self.assertEqual(near['placement']['milliseconds'], 0)
        self.assertLess(np.mean([trial['slow'] for trial in near['trials']]), np.mean([trial['slow'] for trial in kubernetes['trials']]))

    def test_the_distance_adds_up_call_by_call(self):
        network = placement.Network(cluster.application(), np.array([[0, 300], [300, 0]]))
        k = cluster.SERVICES.index('cartservice')
        network.reached = np.zeros(cluster.N)
        network.reached[[network.first, k]] = 1, .5
        pods = np.ones((2, cluster.N)) * [[1], [0]]
        self.assertEqual(network.cost(pods.copy()), (0, 0, 0))
        pods[:, k] = 0, 1   # half of the requests cross, once: 300 ms are not enough to be slow
        self.assertEqual(network.cost(pods.copy()), (150, 1, 0))
        network.known.clear()
        network.rtt = network.rtt * 2
        self.assertEqual(network.cost(pods.copy()), (300, 1, .5))

    def test_wrong_clusters_are_refused(self):
        for changes in ({'links': [{'clusters': ['rome', 'paris'], 'rttMilliseconds': 1}]}, {'links': many(1, 1, 1)['links'] * 2},
                        {'clusters': many(1, 1, 1)['clusters'][:1] * 2, 'links': []}):
            with self.assertRaises(server.Failure):
                server.simulate({**request(), **many(1, 1, 1), **changes}, lambda *_: None)


class CalibrationTests(unittest.TestCase):
    """A made-up cluster, whose truth is known, is learned from runs on it."""

    def means(self, profile, load):
        runs = [cluster.simulate({'profile': profile, 'seed': 50 + seed, 'hours': 2.5, 'load': load, 'hpa': HPA}) for seed in range(3)]
        cluster.use(cluster.REFERENCE)
        return [float(np.mean([run[key] for run in runs])) for key in ('slow', 'pods')]

    def test_a_profile_predicts_a_cluster_far_better_than_the_reference(self):
        truth = recorder.world(cores=12, memory=24, speed=1.6, crowding=.9)
        run = recorder.record(truth, recorder.plan_load(100, 300))
        profile = json.loads(json.dumps(calibrate.calibrate(cluster.REFERENCE, [run])))
        load = {**WAVE, 'high': 300}
        (slow, pods), (known_slow, known_pods), (blind_slow, _) = (self.means(p, load) for p in (
            truth, profile, calibrate.for_hardware(cluster.REFERENCE, {'cores': 12, 'memoryGiB': 24})))
        self.assertLess(abs(known_slow - slow), .03)
        self.assertGreater(abs(blind_slow - slow), .2)
        self.assertLess(abs(known_pods / pods - 1), .1)
        self.assertEqual((profile['hardware']['cores'], profile['calibration']['runs']), (12, 1))
        np.testing.assert_allclose(profile['coverage']['load'], [100, 300], atol=6)

    def test_another_application_is_learned_from_nothing_but_its_runs(self):
        truth = recorder.world(cores=16, memory=32, speed=1, crowding=1)
        truth['services'] = {f'shop-{index}': service for index, service in enumerate(list(truth['services'].values())[:4])}
        profile = calibrate.calibrate(cluster.REFERENCE, [recorder.record(truth, recorder.plan_load(80, 260), seed) for seed in (1, 2)])
        self.assertEqual(list(profile['services']), ['shop-0', 'shop-1', 'shop-2', 'shop-3'])
        self.assertLess(abs(self.means(profile, WAVE)[1] / self.means(truth, WAVE)[1] - 1), .15)

    def test_the_slow_requests_of_overloaded_pods_are_not_counted_twice(self):
        reference = copy.deepcopy(cluster.REFERENCE)
        reference['services']['cartservice']['overload'] *= 5
        truth = recorder.world(cores=16, memory=32, speed=1, crowding=.6)   # its nodes never fill up
        truth['services'] = copy.deepcopy(reference['services'])
        profile = calibrate.calibrate(reference, [recorder.record(truth, recorder.plan_load(100, 270))])
        real, expected = profile['calibration']['check']['slow']
        self.assertGreater(real, .02)
        self.assertLess(abs(expected / real - 1), .15)
        self.assertLess(profile['slow']['share'][1], .005)   # the nodes are not to blame

    def test_runs_with_other_requests_tell_what_requests_do(self):
        truth = recorder.world(cores=16, memory=32, speed=1.2, crowding=1)
        truth['serviceWaiting'] = [1, 7.5, -.1]   # unlike the reference, small requests alone slow nothing down
        load = recorder.plan_load(100, 300)
        learned = lambda shares: calibrate.calibrate(cluster.REFERENCE, [recorder.record(truth, load, seed, requests=share)
                                                                         for seed, share in enumerate(shares)][::-1])
        same, different = learned([1, 1, 1]), learned([1, .5, 1.5])
        wrong = lambda profile: abs(profile['serviceWaiting'][2] - truth['serviceWaiting'][2])
        self.assertLess(wrong(different), wrong(same) / 2)

    def test_the_cpu_of_a_slow_start_is_not_a_cost_of_every_pod(self):
        truth = recorder.world(cores=16, memory=32, speed=1.2, crowding=1)
        runs = [recorder.record(truth, recorder.plan_load(100, 300), seed, requests=.5) for seed in range(3)]
        java = calibrate.calibrate(cluster.REFERENCE, runs)['services']['adservice']
        self.assertLess(abs(java['cpuPod'] / truth['services']['adservice']['cpuPod'] - 1), .3)

    def test_a_simulation_starts_from_the_usual_requests(self):
        run = lambda request: {'pods': [{'service': 'web', 'first': 0, 'request': [None, request]}, {'service': 'web', 'first': 30, 'request': [9]}]}
        for newest_first, usual in (([.1], .1), ([.05, .1], .1), ([.15, .1], .1), ([.15, .05, .1], .1), ([.1, .15, .05, .1], .1), ([None], None)):
            self.assertEqual(calibrate.deployed([run(value) for value in newest_first], 'web', 'request'), usual)

    def test_runs_that_teach_nothing_are_refused(self):
        truth = recorder.world()
        run = recorder.record(truth, recorder.plan_load(100, 200)[:180])
        with self.assertRaisesRegex(calibrate.NotEnough, 'too short'):
            calibrate.calibrate(cluster.REFERENCE, [run])
        with self.assertRaises(calibrate.NotEnough):
            calibrate.calibrate(cluster.REFERENCE, [{**run, 'pods': []}])
        # Runs from before the cluster changed its nodes are left out.
        long = recorder.record(truth, recorder.plan_load(100, 200))
        other = {**long, 'nodes': [{'cores': 99, 'memoryGiB': 1}]}
        self.assertEqual(calibrate.calibrate(cluster.REFERENCE, [long, other])['calibration']['runs'], 1)


class SimulationTests(unittest.TestCase):
    def test_a_repository_autoscaler_runs_beside_the_hpa(self):
        steps = []
        result = server.simulate(request(code(FIXED, PODS='3')), lambda *step: steps.append(step))
        self.assertEqual((steps[0], steps[-1], steps), ((0, 4), (4, 4), sorted(steps)))
        hpa, mine = result['autoscalers']
        self.assertEqual([mine['name'], len(mine['trials']), len(result['load'])], ['mine', 2, 120])
        self.assertTrue(all(service['pods'] > 2.9 and service['cpuRequest'] == 0.2 for service in mine['services'][:3]))
        # the first hour belongs to the HPA for both
        pods = mine['series']['pods']['middle']
        self.assertGreater(len(set(pods[5:60])), 5)
        self.assertEqual(set(pods[70:]), {3 * cluster.N})
        self.assertNotEqual(hpa['series']['pods'], mine['series']['pods'])
        self.assertLess(len(json.dumps(result)), 200_000)

    def test_a_repetition_tells_how_far_it_is(self):
        with tempfile.TemporaryDirectory() as folder:
            path = os.path.join(folder, 'progress')
            self.assertEqual(server.progress_of(path, 4), 0)
            for size, share in ((0, 0), (1, .25), (400, .99)):
                with open(path, 'wb') as file:
                    file.write(b'.' * size)
                self.assertEqual(server.progress_of(path, 4), share)

    def test_errors_of_the_code_are_reported_with_its_name(self):
        for source, message in (('def decide(services, node, seconds): return missing', "mine stopped with an error: NameError"),
                                ('def decide(services, node, seconds): return {"frontend": {"replicas": -2}}', 'invalid replicas for frontend'),
                                ('X = 1', "no attribute 'decide'")):
            with self.assertRaisesRegex(server.Failure, message):
                server.simulate(request(code(source)), lambda *_: None)
        with self.assertRaisesRegex(server.Failure, 'invalid path'):
            server.simulate(request({**code(''), 'files': {'../outside.py': ''}}), lambda *_: None)


class SocketTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path = os.path.join(folder.name, 's.sock')
        service = server.serve(self.path)
        threading.Thread(target=service.serve_forever, daemon=True).start()
        self.addCleanup(service.server_close)
        self.addCleanup(service.shutdown)

    def call(self, method, path, body=None):
        connection = http.client.HTTPConnection('simulator')
        connection.sock = socket.socket(socket.AF_UNIX)
        connection.sock.connect(self.path)
        connection.request(method, path, json.dumps(body) if body else None)
        return connection.getresponse()

    def test_the_reference_and_a_simulation_are_served(self):
        reference = json.load(self.call('GET', '/reference'))
        self.assertEqual((reference['hardware']['cores'], len(reference['validation'])), (16, 7))
        lines = [json.loads(line) for line in self.call('POST', '/simulations', request())]
        self.assertEqual(lines[0], {'done': 0, 'total': 2})
        self.assertIn('result', lines[-1])
        runs = [recorder.record(recorder.world(), recorder.plan_load(100, 200))]
        profile = json.load(self.call('POST', '/calibrations', {'runs': runs}))
        self.assertEqual((profile['hardware']['cores'], profile['version']), (24, reference['version']))
        self.assertEqual(self.call('POST', '/calibrations', {'runs': [{**runs[0], 'nodes': []}]}).status, 422)
        self.assertEqual(self.call('POST', '/calibrations', {'runs': [{**runs[0], 'rps': None}]}).status, 500)
        for world in ({'profile': profile}, {'hardware': {'nodes': 2, 'cores': 8, 'memoryGiB': 16}}):
            lines = [json.loads(line) for line in self.call('POST', '/simulations', {**request(), **world})]
            self.assertEqual(set(lines[-1]['result']['autoscalers'][0]['unknown']), {'load', 'nodes', 'newPods', 'services'})
        lines = [json.loads(line) for line in self.call('POST', '/simulations', request(code('boom')))]
        self.assertIn("name 'boom' is not defined", lines[-1]['error'])

    def test_a_simulation_ends_when_nobody_listens_and_only_one_runs(self):
        endless = request(code('import time\ndef decide(*_): time.sleep(60)'))
        response = self.call('POST', '/simulations', endless)
        response.readline()
        self.assertEqual(self.call('POST', '/simulations', request()).status, 409)
        response.close()
        deadline = time.monotonic() + 10
        while server.Handler.busy.locked() and time.monotonic() < deadline:
            time.sleep(.1)
        self.assertFalse(server.Handler.busy.locked())


if __name__ == '__main__':
    unittest.main()
