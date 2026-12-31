"""The schedulers a simulation can try: that of Kubernetes, with one of its scoring strategies, or the code of a
repository, whose module kubephos_scheduling is described in simulator/README.md."""
import importlib
import sys

MODULE = 'kubephos_scheduling'
SCORING = ('LeastAllocated', 'MostAllocated')


class KubernetesScheduler:
    """The scores of the Kubernetes scheduler that matter here: the CPU and the memory reserved on a node, which it
    evens out or, with MostAllocated, packs; how balanced the two are; and few pods of the same service on it. Every
    cluster has a scheduler of its own, and the pods of a service are split evenly between the clusters."""

    def __init__(self, scoring):
        if scoring not in SCORING:
            raise ValueError(f'unknown scoring strategy: {scoring}')
        self.packs = scoring == 'MostAllocated'

    def choose(self, pod, nodes):
        there, free = {}, {}
        for node in nodes.values():
            name = node['cluster']
            there[name] = node['cluster_services'].get(pod['service'], 0)
            free[name] = free.get(name, 0) + node['free_cores']
        chosen = min(there, key=lambda name: (there[name], -free[name]))
        nodes = {name: node for name, node in nodes.items() if node['cluster'] == chosen}
        most = max(node['services'].get(pod['service'], 0) for node in nodes.values()) or 1

        def score(node):
            cpu = 1 - (node['free_cores'] - pod['cpu_request']) / node['cores']
            memory = 1 - (node['free_memory'] - pod['memory_request']) / node['memory']
            reserved = (cpu + memory) / 2
            spread = 1 - node['services'].get(pod['service'], 0) / most
            return (reserved if self.packs else 1 - reserved) + 1 - abs(cpu - memory) / 2 + 2 * spread

        return max(nodes, key=lambda name: score(nodes[name]))


class RepositoryScheduler:
    """A scheduler of a Git repository: choose() of its module."""

    def __init__(self, folder):
        sys.dont_write_bytecode = True
        sys.path.insert(0, folder)
        self.choose = importlib.import_module(MODULE).choose


def scheduler_of(settings):
    return RepositoryScheduler(settings['folder']) if 'folder' in settings else KubernetesScheduler(settings['scoring'])
