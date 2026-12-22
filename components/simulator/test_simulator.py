"""Run in the simulator image, or wherever its requirements are installed: python -m unittest."""
import http.client
import json
import os
import socket
import tempfile
import threading
import time
import unittest

import cluster
import server

HPA = {'cpuUtilization': 70, 'minReplicas': 1, 'maxReplicas': 10}
FIXED = '''
import os
WARMUP_SECONDS = 3600
def decide(services, node, seconds):
    print('what an autoscaler prints is not its result')
    assert os.environ['KUBEPHOS_INTERVAL_SECONDS'] == '30' and os.environ['PODS'] and node['free_cores'] >= 0
    assert set(os.environ['KUBEPHOS_TARGETS'].split(',')) == set(services)
    if seconds < WARMUP_SECONDS:
        return {}
    return {name: {'replicas': int(os.environ['PODS']), 'cpu_request': 0.2} for name in services}
'''


def code(source, **environment):
    return {'name': 'mine', 'files': {'kubephos_simulation.py': source}, 'interval': 30, 'environment': environment}


def request(*autoscalers, **conditions):
    return {'load': 'wave', 'hours': 1, 'trials': 2, 'hpa': HPA, **conditions,
            'autoscalers': [{'name': 'HPA', 'hpa': HPA}, *autoscalers]}


class ClusterTests(unittest.TestCase):
    def test_every_load_and_condition_gives_a_repeatable_result(self):
        for load in [*cluster.LOADS, 'mixed']:
            job = {'seed': 1, 'hours': 1.5, 'load': load, 'hpa': HPA, 'app': 2, 'appChanges': True, 'sharedNodes': True}
            first = cluster.simulate(job)
            self.assertEqual(first, cluster.simulate(job), load)
            self.assertTrue(0 < first['slow'] < 1 and first['pods'] >= cluster.N and len(first['series']['slow']) == 90, load)

    def test_an_hpa_keeps_its_bounds_and_follows_its_target(self):
        few, many = (cluster.simulate({'seed': 1, 'hours': 2, 'load': 'wave', 'hpa': {**HPA, 'cpuUtilization': target}})
                     for target in (90, 40))
        self.assertLess(few['pods'], many['pods'])
        fixed = cluster.simulate({'seed': 1, 'hours': 2, 'load': 'wave', 'hpa': {**HPA, 'minReplicas': 2, 'maxReplicas': 2}})
        self.assertEqual({service['pods'] for service in fixed['services']}, {2})

    def test_an_invalid_decision_is_refused(self):
        for key, value in (('replicas', -1), ('cpu_request', float('nan')), ('cpu_limit', '1'), ('speed', 1)):
            with self.assertRaises(ValueError):
                cluster.positive(value, key, 'frontend')


class SimulationTests(unittest.TestCase):
    def test_a_repository_autoscaler_runs_beside_the_hpa(self):
        steps = []
        result = server.simulate(request(code(FIXED, PODS='3')), lambda *step: steps.append(step))
        self.assertEqual((steps[0], steps[-1]), ((0, 4), (4, 4)))
        hpa, mine = result['autoscalers']
        self.assertEqual([mine['name'], len(mine['trials']), len(result['load'])], ['mine', 2, 120])
        self.assertTrue(all(service['pods'] > 2.9 and service['cpuRequest'] == 0.2 for service in mine['services'][:3]))
        # the first hour belongs to the HPA for both
        pods = mine['series']['pods']['middle']
        self.assertGreater(len(set(pods[5:60])), 5)
        self.assertEqual(set(pods[70:]), {3 * cluster.N})
        self.assertNotEqual(hpa['series']['pods'], mine['series']['pods'])
        self.assertLess(len(json.dumps(result)), 200_000)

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
        self.assertEqual((reference['hardware']['cores'], len(reference['validation'])), (16, 3))
        lines = [json.loads(line) for line in self.call('POST', '/simulations', request())]
        self.assertEqual(lines[0], {'done': 0, 'total': 2})
        self.assertIn('result', lines[-1])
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
