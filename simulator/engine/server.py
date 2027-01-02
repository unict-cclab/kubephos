"""The simulator, on a Unix socket: KubePhos sends the settings and the code of the autoscalers, and reads
one line of progress at a time, then the result. The code runs here and nowhere near KubePhos: the container has no
network, no credentials and nothing to write but /tmp."""
import json
import os
import signal
import subprocess
import sys
import tempfile
import threading
import traceback
from concurrent.futures import FIRST_COMPLETED, ThreadPoolExecutor, wait
from http.server import BaseHTTPRequestHandler
from socketserver import ThreadingMixIn, UnixStreamServer

import numpy as np

import calibrate
import cluster

HERE = os.path.dirname(os.path.abspath(__file__))
SOCKET = os.environ.get('SIMULATOR_SOCKET', '/run/simulator/simulator.sock')
WORKERS = max(1, min(8, (os.cpu_count() or 2) // 2))   # half of the machine, which runs KubePhos too
TRIAL_TIMEOUT = 300      # seconds for one repetition, and more for every hour it simulates
TRIAL_TIMEOUT_PER_HOUR = 5
BODY_LIMIT = 32 << 20
SHOWN = ('slow', 'cores', 'pods', 'nodeWaiting')       # the series people see


class Failure(Exception):
    """An autoscaler that stopped with an error; the message is for whoever runs the simulation."""


class Trials:
    """The processes of one simulation, which end together."""

    def __init__(self):
        self.lock, self.running, self.stopped = threading.Lock(), set(), False

    def run(self, name, job, environment):
        script = 'placement.py' if 'scheduler' in job or 'descheduler' in job or job.get('clusters') else 'cluster.py'
        limit = TRIAL_TIMEOUT + TRIAL_TIMEOUT_PER_HOUR * job['hours']
        with self.lock:
            if self.stopped:
                return None
            process = subprocess.Popen(
                [sys.executable, '-B', '-W', 'ignore', os.path.join(HERE, script)], text=True, encoding='utf-8',
                stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True,
                env={'PATH': os.environ.get('PATH', ''), 'HOME': '/tmp', **environment, 'OPENBLAS_NUM_THREADS': '1'})
            self.running.add(process)
        try:
            output, errors = process.communicate(json.dumps(job), timeout=limit)
        except subprocess.TimeoutExpired:
            raise Failure(f'{name} took more than {limit // 60:.0f} minutes for one repetition.') from None
        finally:
            kill(process)
            with self.lock:
                self.running.discard(process)
        if self.stopped:
            return None
        if process.returncode != 0:
            lines = errors.strip().splitlines() or ['it stopped without a message']
            raise Failure(f'{name} stopped with an error: {lines[-1][:300]}')
        return json.loads(output)

    def stop(self):
        with self.lock:
            self.stopped = True
            for process in self.running:
                kill(process)


def kill(process):
    """The process and all it started."""
    try:
        os.killpg(process.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


def progress_of(path, hours):
    """The share of a repetition that is done. The code of the autoscaler could change the file: it is never read."""
    try:
        return min(os.path.getsize(path) / hours, .99)
    except OSError:   # it has not started
        return 0


def write_files(folder, files):
    for path, content in files.items():
        target = os.path.realpath(os.path.join(folder, path))
        if not target.startswith(os.path.realpath(folder) + os.sep):
            raise Failure('The code of an autoscaler has an invalid path.')
        os.makedirs(os.path.dirname(target), exist_ok=True)
        with open(target, 'w', encoding='utf-8') as file:
            file.write(content)


def check_clusters(clusters, links):
    names = [item['name'] for item in clusters]
    if not all(names) or len(set(names)) < len(names):
        raise Failure('Every cluster needs a name of its own.')
    if any(item['hardware'][key] <= 0 for item in clusters for key in ('nodes', 'cores', 'memoryGiB')):
        raise Failure('Every cluster needs nodes, cores and memory.')
    pairs = [frozenset(link['clusters']) for link in links]
    if any(len(pair) != 2 or not pair <= set(names) for pair in pairs) or len(set(pairs)) < len(pairs):
        raise Failure('Each latency needs two different clusters of the simulation, once.')
    if any(link['rttMilliseconds'] < 0 for link in links):
        raise Failure('A latency cannot be negative.')


def simulate(request, progress):
    """Runs every autoscaler, scheduler or descheduler on the same loads. progress(done, total) raises when nobody listens
    any more."""
    kind = next((kind for kind in ('schedulers', 'deschedulers') if request.get(kind)), 'autoscalers')
    strategies = request[kind]
    profile = request.get('profile') or cluster.REFERENCE
    clusters = request.get('clusters') or []
    check_clusters(clusters, request.get('links') or [])
    if clusters:   # the profile, on nodes as large as all of them
        profile = calibrate.for_hardware(profile, {key: sum(item['hardware'][key] for item in clusters) for key in ('cores', 'memoryGiB')})
    elif request.get('hardware'):
        profile = calibrate.for_hardware(profile, request['hardware'])
    services = list(profile['services'])
    trials = Trials()
    with tempfile.TemporaryDirectory(prefix='simulation-') as folder, ThreadPoolExecutor(WORKERS) as pool:
        jobs = {}
        for index, strategy in enumerate(strategies):
            job = {'profile': profile, 'hpa': strategy.get('hpa') or request['hpa']}
            environment, code = {}, os.path.join(folder, str(index))
            if 'files' in strategy:
                write_files(code, strategy['files'])
                environment = {**strategy.get('environment', {}), 'KUBEPHOS_TARGETS': ','.join(services)}
            if kind == 'schedulers':
                job['scheduler'] = {'folder': code} if 'files' in strategy else {'scoring': strategy['scoring']}
            elif kind == 'deschedulers':   # one without files and plugins evicts nothing: the others are compared with it
                settings = {'folder': code} if 'files' in strategy else {'plugins': strategy['plugins']} if strategy.get('plugins') else None
                job['descheduler'] = settings and {**settings, 'interval': strategy['interval']}
            elif 'files' in strategy:
                job.update(folder=code, interval=strategy['interval'])
                environment['KUBEPHOS_INTERVAL_SECONDS'] = str(strategy['interval'])
            for trial in range(request['trials']):
                job = {**job, 'progress': os.path.join(folder, f'progress-{index}-{trial}'), 'seed': 100 + trial, 'app': trial if request.get('otherApps') else None,
                       'hours': request['hours'] + cluster.SETTLING / 3600,
                       **{key: request.get(key) for key in ('load', 'resources', 'appChanges', 'sharedNodes', 'clusters', 'links')}}
                jobs[pool.submit(trials.run, strategy['name'], job, environment)] = (index, trial, job['progress'])
        runs = [[None] * request['trials'] for _ in strategies]
        waiting = set(jobs)
        try:
            progress(0, len(jobs))
            while waiting:
                finished, waiting = wait(waiting, timeout=1, return_when=FIRST_COMPLETED)
                for future in finished:
                    index, trial, _ = jobs[future]
                    runs[index][trial] = future.result()
                progress(round(len(jobs) - len(waiting) + sum(progress_of(jobs[future][2], request['hours']) for future in waiting), 2), len(jobs))
        finally:
            trials.stop()
            for future in waiting:
                future.cancel()
    return {
        'pointMinutes': runs[0][0]['pointMinutes'],
        'load': np.round(np.median([run['series']['load'] for run in runs[0]], axis=0), 1).tolist(),
        kind: [{'name': strategy['name'], **summary(runs[index], services)} for index, strategy in enumerate(strategies)],
    }


def summary(runs, services):
    """The means of every repetition, and what is typical over time and service by service."""
    rows = [{'name': name, **{key: round(float(np.mean([run['services'][k][key] for run in runs])), 4)
                              for key in ('pods', 'cpuRequest', 'utilization')}} for k, name in enumerate(services)]
    share = lambda pick: round(float(np.mean([pick(run['unknown']) for run in runs])), 4)
    return {
        'trials': [{key: run[key] for key in ('slow', 'cost', 'cores', 'memory', 'pods', 'born')} for run in runs],
        'series': {name: typical(np.array([run['series'][name] for run in runs]), name == 'slow', runs[0]['pointMinutes']) for name in SHOWN},
        'services': rows,
        # the share of the time spent beyond what the profile has seen
        'unknown': {**{key: share(lambda unknown: unknown[key]) for key in ('load', 'nodes', 'newPods')},
                    'services': {name: value for name in services if (value := share(lambda unknown: unknown['services'].get(name, 0))) > 0.01}},
        **({'placement': placement([run['placement'] for run in runs])} if 'placement' in runs[0] else {}),
    }


def placement(runs):
    """The means of where the pods were."""
    average = lambda pick: round(float(np.mean([pick(run) for run in runs])), 4)
    return {
        **{key: average(lambda run: run[key]) for key in ('imbalance', 'pending', 'evictions', 'together', 'milliseconds', 'crossing')},
        'nodes': [{'name': node['name'], 'cluster': node['cluster'], **{key: average(lambda run: run['nodes'][n][key]) for key in ('use', 'reserved')},
                   'pods': {service: average(lambda run: run['nodes'][n]['pods'][service]) for service in node['pods']}}
                  for n, node in enumerate(runs[0]['nodes'])],
    }


def typical(values, slow, minutes):
    if slow and minutes < 5:   # single minutes jump too much to be read
        values = np.array([np.convolve(np.pad(row, 2, mode='edge'), np.ones(5) / 5, 'valid') for row in values])
    middle = values.mean(axis=0) if slow else np.median(values, axis=0)
    low, high = np.percentile(values, [25, 75], axis=0)
    return {key: np.round(row, 4).tolist() for key, row in (('middle', middle), ('low', low), ('high', high))}


class Handler(BaseHTTPRequestHandler):
    busy = threading.Lock()

    def address_string(self):
        return 'kubephos'

    def log_request(self, *_):
        pass

    def do_GET(self):
        if self.path == '/reference':
            reference = cluster.REFERENCE
            self.answer(200, {key: reference[key] for key in ('version', 'description', 'hardware', 'coverage', 'services', 'validation')})
        else:
            self.answer(404, {'error': 'not found'})

    def do_POST(self):
        size = int(self.headers.get('Content-Length') or 0)
        if self.path not in ('/simulations', '/calibrations') or not 0 < size <= BODY_LIMIT:
            self.answer(400, {'error': 'invalid request'})
            return
        request = json.loads(self.rfile.read(size))
        if self.path == '/calibrations':
            try:
                self.answer(200, calibrate.calibrate(cluster.REFERENCE, request['runs']))
            except calibrate.NotEnough as error:
                self.answer(422, {'error': str(error)})
            except Exception:   # the runs, not the simulator, are at fault: KubePhos must not try them for ever
                traceback.print_exc()
                self.answer(500, {'error': 'The runs could not be used.'})
            return
        if not Handler.busy.acquire(blocking=False):
            self.answer(409, {'error': 'A simulation is already running.'})
            return
        try:
            self.start(200, 'application/x-ndjson')
            try:
                self.line({'result': simulate(request, lambda done, total: self.line({'done': done, 'total': total}))})
            except Failure as error:
                self.line({'error': str(error)})
        except (BrokenPipeError, ConnectionResetError):
            pass   # KubePhos stopped the simulation
        finally:
            Handler.busy.release()

    def start(self, status, kind):
        self.send_response(status)
        self.send_header('Content-Type', kind)
        self.end_headers()

    def line(self, value):
        self.wfile.write(json.dumps(value).encode() + b'\n')

    def answer(self, status, value):
        self.start(status, 'application/json')
        self.line(value)


class Server(ThreadingMixIn, UnixStreamServer):
    daemon_threads = True


def serve(path=SOCKET):
    if os.path.exists(path):
        os.unlink(path)
    server = Server(path, Handler)
    os.chmod(path, 0o666)   # KubePhos runs as another user; only its containers mount the folder
    return server


if __name__ == '__main__':
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    serve().serve_forever()
