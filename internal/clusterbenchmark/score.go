// Package clusterbenchmark measures the application nodes of a cluster with node-bench and
// scores them from 1 to 100 against a reference machine.
package clusterbenchmark

import (
	"math"
)

// Machine is what node-bench machine measures on a node.
type Machine struct {
	Threads             int     `json:"threads"`
	CPUSingleMBps       float64 `json:"cpuSingleMBps"`
	CPUMultiMBps        float64 `json:"cpuMultiMBps"`
	MemoryCopyGBps      float64 `json:"memoryCopyGBps"`
	DiskWriteMBps       float64 `json:"diskWriteMBps"`
	DiskRandomWriteIOPS float64 `json:"diskRandomWriteIOPS"`
}

// Network is what node-bench network measures from a node to the next one.
type Network struct {
	Peer                string  `json:"peer"`
	ThroughputMbps      float64 `json:"throughputMbps"`
	LatencyMicroseconds float64 `json:"latencyMicroseconds"`
}

// Scores rate a node from 1 to 100; 50 is the reference machine, each doubling of speed
// adds 25 points and each halving takes 25 away.
type Scores struct {
	Overall int  `json:"overall"`
	CPU     int  `json:"cpu"`
	Memory  int  `json:"memory"`
	Disk    int  `json:"disk"`
	Network *int `json:"network,omitempty"`
}

// Node is the measures and scores of one node.
type Node struct {
	Name    string   `json:"name"`
	Machine Machine  `json:"machine"`
	Network *Network `json:"network,omitempty"`
	Scores  Scores   `json:"scores"`
	// MemoryBytes is the memory Kubernetes lets the pods of the node use.
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
}

// Result is a benchmark of the application nodes of a cluster.
type Result struct {
	Score     int    `json:"score"`
	Nodes     []Node `json:"nodes"`
	Threads   int    `json:"threads"`
	Reference string `json:"reference"`
	// Members are the clusters of a multi cluster environment, whose nodes are named
	// c1/, c2/… in their order; Areas names the connection of each, which clusters of the
	// same site share; Links is the network between them.
	Members []string `json:"members,omitempty"`
	Areas   []string `json:"areas,omitempty"`
	Links   []Link   `json:"links,omitempty"`
}

// The reference machine scores 50 on every measure: a virtual machine with 4 vCPUs of a
// recent server, an SSD and a 10 GbE network.
var (
	referenceMachine = Machine{Threads: 4, CPUSingleMBps: 1500, CPUMultiMBps: 6000, MemoryCopyGBps: 10, DiskWriteMBps: 500, DiskRandomWriteIOPS: 5000}
	referenceNetwork = Network{ThroughputMbps: 5000, LatencyMicroseconds: 200}
)

// ReferenceDescription names the machine that scores 50.
const ReferenceDescription = "50 points: a virtual machine with 4 vCPUs of a recent server, an SSD and a 10 GbE network"

// points rates value against reference on a logarithmic scale; lower is better when
// inverse is set, as for latency.
func points(value, reference float64, inverse bool) float64 {
	if value <= 0 {
		if inverse {
			return 100
		}
		return 1
	}
	ratio := value / reference
	if inverse {
		ratio = reference / value
	}
	return math.Min(100, math.Max(1, 50+25*math.Log2(ratio)))
}

func rounded(value float64) int { return int(math.Round(value)) }

// Score rates the measures of a node. The processor counts for 40%, memory, disk and
// network for 20% each; without a network measure, the others share its weight.
func Score(machine Machine, network *Network) Scores {
	cpu := 0.4*points(machine.CPUSingleMBps, referenceMachine.CPUSingleMBps, false) + 0.6*points(machine.CPUMultiMBps, referenceMachine.CPUMultiMBps, false)
	memory := points(machine.MemoryCopyGBps, referenceMachine.MemoryCopyGBps, false)
	disk := 0.5*points(machine.DiskWriteMBps, referenceMachine.DiskWriteMBps, false) + 0.5*points(machine.DiskRandomWriteIOPS, referenceMachine.DiskRandomWriteIOPS, false)
	scores := Scores{CPU: rounded(cpu), Memory: rounded(memory), Disk: rounded(disk)}
	overall := (0.4*cpu + 0.2*memory + 0.2*disk) / 0.8
	if network != nil {
		value := 0.6*points(network.ThroughputMbps, referenceNetwork.ThroughputMbps, false) + 0.4*points(network.LatencyMicroseconds, referenceNetwork.LatencyMicroseconds, true)
		score := rounded(value)
		scores.Network = &score
		overall = 0.4*cpu + 0.2*memory + 0.2*disk + 0.2*value
	}
	scores.Overall = rounded(overall)
	return scores
}

// Summarize scores every node and the cluster, the mean of its nodes.
func Summarize(nodes []Node) Result {
	result := Result{Nodes: nodes, Reference: ReferenceDescription}
	total := 0
	for index := range result.Nodes {
		result.Nodes[index].Scores = Score(result.Nodes[index].Machine, result.Nodes[index].Network)
		total += result.Nodes[index].Scores.Overall
		result.Threads += result.Nodes[index].Machine.Threads
	}
	if len(nodes) > 0 {
		result.Score = rounded(float64(total) / float64(len(nodes)))
	}
	return result
}
