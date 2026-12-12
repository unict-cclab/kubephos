package modelai

import (
	"fmt"
	"slices"
)

// Model is a model an AI server can run, with the exact file to download. Every model is
// Apache 2.0. Files are GGUF builds pinned to a repository revision and checked against
// their SHA-256 before the model server ever reads them: the official Qwen builds where
// Qwen publishes them, else the LM Studio build of the official weights (Qwen publishes
// Qwen 4 only as safetensors, which the model server cannot read).
type Model struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	File        string `json:"-"`
	URL         string `json:"-"`
	SHA256      string `json:"-"`
	SizeBytes   int64  `json:"sizeBytes"`
	// Quality orders the models from the simplest (1) to the most capable.
	Quality int `json:"quality"`
	// Minimum runs the model; Recommended runs it at a comfortable speed on CPUs alone.
	Minimum     Capacity `json:"minimum"`
	Recommended Capacity `json:"recommended"`
}

// Capacity is what a machine offers or a model needs.
type Capacity struct {
	Cores     int `json:"cores"`
	MemoryMiB int `json:"memoryMiB"`
	DiskGiB   int `json:"diskGiB"`
}

func (have Capacity) covers(need Capacity) bool {
	return have.Cores >= need.Cores && have.MemoryMiB >= need.MemoryMiB && have.DiskGiB >= need.DiskGiB
}

// Memory is the model file plus room for the conversation and the system; disk is the
// system, the model server with its backend, and the model file.
var Models = []Model{
	{ID: "qwen3-4b", Name: "Qwen3 4B", Description: "Fast, for short and simple answers.", Quality: 1,
		File: "Qwen3-4B-Q4_K_M.gguf", SizeBytes: 2497280256,
		URL:     "https://huggingface.co/Qwen/Qwen3-4B-GGUF/resolve/bc640142c66e1fdd12af0bd68f40445458f3869b/Qwen3-4B-Q4_K_M.gguf",
		SHA256:  "7485fe6f11af29433bc51cab58009521f205840f5b4ae3a32fa7f92e8534fdf5",
		Minimum: Capacity{Cores: 2, MemoryMiB: 6144, DiskGiB: 28}, Recommended: Capacity{Cores: 4, MemoryMiB: 8192, DiskGiB: 28}},
	{ID: "qwen3-8b", Name: "Qwen3 8B", Description: "Balanced: good answers at a reasonable speed.", Quality: 2,
		File: "Qwen3-8B-Q4_K_M.gguf", SizeBytes: 5027783488,
		URL:     "https://huggingface.co/Qwen/Qwen3-8B-GGUF/resolve/7c41481f57cb95916b40956ab2f0b139b296d974/Qwen3-8B-Q4_K_M.gguf",
		SHA256:  "d98cdcbd03e17ce47681435b5150e34c1417f50b5c0019dd560e4882c5745785",
		Minimum: Capacity{Cores: 4, MemoryMiB: 10240, DiskGiB: 32}, Recommended: Capacity{Cores: 8, MemoryMiB: 16384, DiskGiB: 32}},
	{ID: "qwen3-14b", Name: "Qwen3 14B", Description: "More thorough answers; slower without many cores.", Quality: 3,
		File: "Qwen3-14B-Q4_K_M.gguf", SizeBytes: 9001752960,
		URL:     "https://huggingface.co/Qwen/Qwen3-14B-GGUF/resolve/530227a7d994db8eca5ab5ced2fb692b614357fd/Qwen3-14B-Q4_K_M.gguf",
		SHA256:  "500a8806e85ee9c83f3ae08420295592451379b4f8cf2d0f41c15dffeb6b81f0",
		Minimum: Capacity{Cores: 8, MemoryMiB: 14336, DiskGiB: 36}, Recommended: Capacity{Cores: 16, MemoryMiB: 24576, DiskGiB: 36}},
	// A mixture of experts: it reads only 3B of its 30B parameters per word, so it is fast
	// for its quality but needs the memory of the whole model.
	{ID: "qwen3-30b-a3b", Name: "Qwen3 30B-A3B", Description: "The most capable; fast for its size, but needs a lot of memory.", Quality: 4,
		File: "Qwen3-30B-A3B-Q4_K_M.gguf", SizeBytes: 18556685824,
		URL:     "https://huggingface.co/Qwen/Qwen3-30B-A3B-GGUF/resolve/e4d4bafdfb96a411a163846265362aceb0b9c63a/Qwen3-30B-A3B-Q4_K_M.gguf",
		SHA256:  "0d003f6662faee786ed5da3e31b29c978de5ae5d275c8794c606a7f3c01aa8f5",
		Minimum: Capacity{Cores: 8, MemoryMiB: 24576, DiskGiB: 44}, Recommended: Capacity{Cores: 12, MemoryMiB: 32768, DiskGiB: 44}},
	// Also reads 3B parameters per word, out of 35B plus 20B of n-gram embeddings: as fast
	// as Qwen3 30B-A3B, but its file is twice as large.
	{ID: "qwen4-35b-a3b", Name: "Qwen4 35B-A3B", Description: "The newest and most capable; needs a large machine.", Quality: 5,
		File: "Qwen4-35B-A3B-Q4_K_M.gguf", SizeBytes: 36078191840,
		URL:     "https://huggingface.co/lmstudio-community/Qwen4-35B-A3B-GGUF/resolve/bfb8d610311d828f233e15a756c7e99210ec1bf2/Qwen4-35B-A3B-Q4_K_M.gguf",
		SHA256:  "f471cd0986419792f35f7f8459f710490375c91eec7960a3a72bbde8fd50b88b",
		Minimum: Capacity{Cores: 8, MemoryMiB: 43008, DiskGiB: 62}, Recommended: Capacity{Cores: 12, MemoryMiB: 49152, DiskGiB: 62}},
}

// Size is a ready-made machine for an AI server.
type Size struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Capacity Capacity `json:"capacity"`
}

var Sizes = []Size{
	{ID: "small", Name: "Small", Capacity: Capacity{Cores: 4, MemoryMiB: 8192, DiskGiB: 40}},
	{ID: "medium", Name: "Medium", Capacity: Capacity{Cores: 8, MemoryMiB: 16384, DiskGiB: 48}},
	{ID: "large", Name: "Large", Capacity: Capacity{Cores: 16, MemoryMiB: 32768, DiskGiB: 64}},
	{ID: "xlarge", Name: "Extra large", Capacity: Capacity{Cores: 16, MemoryMiB: 49152, DiskGiB: 72}},
}

// FindModel returns the catalog model with this ID.
func FindModel(id string) (Model, bool) {
	index := slices.IndexFunc(Models, func(model Model) bool { return model.ID == id })
	if index < 0 {
		return Model{}, false
	}
	return Models[index], true
}

// Fit says how a model suits a machine: it runs comfortably, runs but slowly, or does not
// run, with the reasons.
type Fit string

const (
	FitRecommended Fit = "recommended"
	FitSlow        Fit = "slow"
	FitUnavailable Fit = "unavailable"
)

type Assessment struct {
	Model       Model    `json:"model"`
	Fit         Fit      `json:"fit"`
	Reasons     []string `json:"reasons,omitempty"`
	Recommended bool     `json:"recommended"`
}

// Assess rates every model for a machine's CPU, memory and disk, and marks as recommended
// the most capable one that runs comfortably, else the most capable one that runs at all.
func Assess(machine Capacity) []Assessment {
	assessments := make([]Assessment, len(Models))
	best := -1
	for index, model := range Models {
		assessment := Assessment{Model: model, Fit: FitUnavailable}
		switch {
		case machine.covers(model.Recommended):
			assessment.Fit = FitRecommended
		case machine.covers(model.Minimum):
			assessment.Fit = FitSlow
			assessment.Reasons = shortfalls(machine, model.Recommended, "for a comfortable speed")
		default:
			assessment.Reasons = shortfalls(machine, model.Minimum, "")
		}
		assessments[index] = assessment
	}
	for _, fit := range []Fit{FitRecommended, FitSlow} {
		for index, assessment := range assessments {
			if assessment.Fit == fit && (best < 0 || assessment.Model.Quality > assessments[best].Model.Quality) {
				best = index
			}
		}
		if best >= 0 {
			assessments[best].Recommended = true
			break
		}
	}
	return assessments
}

// Runs tells whether a machine can run a model at all.
func Runs(machine Capacity, model Model) bool { return machine.covers(model.Minimum) }

func shortfalls(have, need Capacity, purpose string) []string {
	suffix := ""
	if purpose != "" {
		suffix = " " + purpose
	}
	reasons := []string{}
	if have.Cores < need.Cores {
		reasons = append(reasons, fmt.Sprintf("Needs %d CPU cores%s; the machine has %d.", need.Cores, suffix, have.Cores))
	}
	if have.MemoryMiB < need.MemoryMiB {
		reasons = append(reasons, fmt.Sprintf("Needs %d GiB of memory%s; the machine has %s.", need.MemoryMiB/1024, suffix, gib(have.MemoryMiB)))
	}
	if have.DiskGiB < need.DiskGiB {
		reasons = append(reasons, fmt.Sprintf("Needs %d GiB of disk; the machine has %d.", need.DiskGiB, have.DiskGiB))
	}
	return reasons
}

func gib(mib int) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GiB", mib/1024)
	}
	return fmt.Sprintf("%.1f GiB", float64(mib)/1024)
}
