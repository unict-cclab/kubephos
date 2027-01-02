"""The deschedulers a simulation can try: that of Kubernetes, with some of its plugins, or the code of a repository,
whose module kubephos_descheduling is described in simulator/README.md. Each one names the pods to evict; the scheduler
then finds a node for those that replace them."""
import importlib
import math
import sys

MODULE = 'kubephos_descheduling'


class KubernetesDescheduler:
    """The plugins of the Kubernetes descheduler that matter here, with the arguments of its policy. Every cluster has
    a descheduler of its own."""

    def __init__(self, plugins):
        self.plugins = {'RemoveDuplicates': self.duplicates, 'LowNodeUtilization': self.low_utilization}
        unknown = set(plugins) - set(self.plugins)
        if unknown:
            raise ValueError(f'the simulator does not have the descheduler plugin {", ".join(sorted(unknown))}')
        self.asked = plugins

    def evict(self, pods, nodes):
        evicted = []
        for cluster in dict.fromkeys(node['cluster'] for node in nodes.values()):
            there = {name: node for name, node in nodes.items() if node['cluster'] == cluster}
            for name, plugin in self.plugins.items():
                if name in self.asked:
                    left = {key: pod for key, pod in pods.items() if pod['node'] in there and key not in evicted}
                    evicted += plugin(left, there, self.asked[name] or {})
        return evicted

    @staticmethod
    def duplicates(pods, nodes, _):
        """The pods of a service beyond its even share of the nodes."""
        found, total = {}, {}
        for name, pod in pods.items():
            found.setdefault((pod['service'], pod['node']), []).append(name)
            total[pod['service']] = total.get(pod['service'], 0) + 1
        return [name for (service, _), names in found.items() for name in names[math.ceil(total[service] / len(nodes)):]]

    @staticmethod
    def low_utilization(pods, nodes, arguments):
        """Pods of the nodes above the target in something, while others are below the thresholds in everything. What
        counts is what pods reserve, in percent, and not what they use."""
        low, target = arguments['thresholds'], arguments['targetThresholds']
        if not low or set(low) != set(target) or not set(low) <= {'cpu', 'memory'}:
            raise ValueError('LowNodeUtilization needs the same thresholds and targetThresholds, of cpu or memory')
        size = {name: {'cpu': node['cores'], 'memory': node['memory']} for name, node in nodes.items()}
        reserved = {name: {'cpu': node['cores'] - node['free_cores'], 'memory': node['memory'] - node['free_memory']} for name, node in nodes.items()}
        percent = lambda name, key: 100 * reserved[name][key] / size[name][key]
        idle = [name for name in nodes if all(percent(name, key) < low[key] for key in low)]
        room = {key: sum(target[key] / 100 * size[name][key] - reserved[name][key] for name in idle) for key in target}
        evicted = []
        for node in sorted(set(nodes) - set(idle), key=lambda name: (-max(percent(name, key) for key in target), name)):
            for name in [name for name, pod in pods.items() if pod['node'] == node]:
                asks = {'cpu': pods[name]['cpu_request'], 'memory': pods[name]['memory_request']}
                if all(percent(node, key) <= target[key] for key in target) or any(room[key] < asks[key] for key in target):
                    break
                evicted.append(name)
                for key in target:
                    reserved[node][key] -= asks[key]
                    room[key] -= asks[key]
        return evicted


class RepositoryDescheduler:
    """A descheduler of a Git repository: evict() of its module."""

    def __init__(self, folder):
        sys.dont_write_bytecode = True
        sys.path.insert(0, folder)
        self.evict = importlib.import_module(MODULE).evict


def descheduler_of(settings):
    return RepositoryDescheduler(settings['folder']) if 'folder' in settings else KubernetesDescheduler(settings['plugins'])
