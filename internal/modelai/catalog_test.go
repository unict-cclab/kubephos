package modelai

import (
	"regexp"
	"testing"
)

func TestEveryModelIsPinnedToAnOfficialFile(t *testing.T) {
	// The official Qwen builds, or the LM Studio build where Qwen publishes no GGUF.
	revision := regexp.MustCompile(`^https://huggingface\.co/(Qwen|lmstudio-community)/Qwen[0-9][A-Za-z0-9.-]*-GGUF/resolve/[0-9a-f]{40}/`)
	sha := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, model := range Models {
		if !revision.MatchString(model.URL) || model.URL[len(model.URL)-len(model.File):] != model.File || !sha.MatchString(model.SHA256) || model.SizeBytes <= 0 {
			t.Fatalf("%s is not pinned to an exact official file", model.ID)
		}
		if !model.Recommended.covers(model.Minimum) || model.Minimum.MemoryMiB*1024*1024 <= int(model.SizeBytes) || model.Minimum.DiskGiB*1024*1024*1024 <= int(model.SizeBytes) {
			t.Fatalf("%s needs less than its own file or recommends less than its minimum", model.ID)
		}
	}
}

func TestEachSizeRecommendsTheMostCapableComfortableModel(t *testing.T) {
	for size, want := range map[string]string{"small": "qwen3-4b", "medium": "qwen3-8b", "large": "qwen3-30b-a3b", "xlarge": "qwen4-35b-a3b"} {
		var machine Capacity
		for _, candidate := range Sizes {
			if candidate.ID == size {
				machine = candidate.Capacity
			}
		}
		recommended := ""
		for _, assessment := range Assess(machine) {
			if assessment.Recommended {
				recommended = assessment.Model.ID
			}
		}
		if recommended != want {
			t.Fatalf("%s size recommends %q, want %q", size, recommended, want)
		}
	}
}

func TestAssessmentExplainsWhatTheMachineLacks(t *testing.T) {
	assessments := Assess(Capacity{Cores: 4, MemoryMiB: 12288, DiskGiB: 30})
	fits := map[string]Fit{}
	for _, assessment := range assessments {
		fits[assessment.Model.ID] = assessment.Fit
	}
	if fits["qwen3-4b"] != FitRecommended || fits["qwen3-8b"] != FitUnavailable || fits["qwen3-30b-a3b"] != FitUnavailable {
		t.Fatalf("fits: %v", fits)
	}
	// 8B fits CPU and memory, but not the disk.
	if reasons := assessments[1].Reasons; len(reasons) != 1 || reasons[0] != "Needs 32 GiB of disk; the machine has 30." {
		t.Fatalf("8B reasons: %v", reasons)
	}
	// A comfortable smaller model beats a larger one that would only run slowly.
	tight := Assess(Capacity{Cores: 4, MemoryMiB: 10240, DiskGiB: 40})
	if slow := tight[1]; slow.Fit != FitSlow || slow.Recommended || slow.Reasons[0] != "Needs 8 CPU cores for a comfortable speed; the machine has 4." {
		t.Fatalf("a model that only runs slowly: %+v", slow)
	}
	if !tight[0].Recommended {
		t.Fatal("the comfortable model is not recommended")
	}
	// With nothing comfortable, the most capable model that runs at all is recommended.
	if onlySlow := Assess(Capacity{Cores: 2, MemoryMiB: 6144, DiskGiB: 28}); onlySlow[0].Fit != FitSlow || !onlySlow[0].Recommended {
		t.Fatalf("slow fallback: %+v", onlySlow[0])
	}
	if none := Assess(Capacity{Cores: 1, MemoryMiB: 2048, DiskGiB: 10}); none[0].Recommended || none[0].Fit != FitUnavailable {
		t.Fatalf("a machine too small for every model: %+v", none[0])
	}
}
