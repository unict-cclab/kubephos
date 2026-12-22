package autoscalersource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"kubephos.dev/kubephos/internal/gitsource"
)

// SimulationModule is the file of the build context that lets the simulator run an
// autoscaler. It is described in docs/simulator.md.
const SimulationModule = "kubephos_simulation.py"

const (
	codeFiles = 500
	codeLimit = 4 << 20
)

// Code is the Python code of an autoscaler at one commit, by path relative to its build
// context, with its descriptor.
type Code struct {
	Descriptor Descriptor
	Files      map[string]string
}

// FetchCode reads the Python code of a commit that the simulator can run.
func FetchCode(ctx context.Context, repository gitsource.Repository, commit string) (Code, error) {
	directory, err := os.MkdirTemp("", "kubephos-simulation-")
	if err != nil {
		return Code{}, err
	}
	defer os.RemoveAll(directory)
	if err := repository.Checkout(ctx, commit, directory); err != nil {
		return Code{}, err
	}
	return readCode(directory)
}

func readCode(directory string) (Code, error) {
	descriptor, err := Read(directory)
	if err != nil {
		return Code{}, err
	}
	// A root never follows a symbolic link out of the repository.
	root, err := os.OpenRoot(directory)
	if err != nil {
		return Code{}, err
	}
	defer root.Close()
	files, size := map[string]string{}, 0
	folder := descriptor.Spec.Build.Context
	err = fs.WalkDir(root.FS(), folder, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == ".git" {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() || path.Ext(name) != ".py" {
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(io.LimitReader(file, codeLimit+1))
		if err != nil {
			return err
		}
		size += len(content)
		if len(files) == codeFiles || size > codeLimit {
			return errors.New("the build context has too much Python code to simulate: at most 500 files and 4 MiB")
		}
		if !utf8.Valid(content) {
			return fmt.Errorf("%s is not UTF-8 text", name)
		}
		if folder != "." {
			name = strings.TrimPrefix(name, folder+"/")
		}
		files[name] = string(content)
		return nil
	})
	if err != nil {
		return Code{}, err
	}
	if _, ok := files[SimulationModule]; !ok {
		return Code{}, fmt.Errorf("the repository has no %s in %s, which tells the simulator how to run the autoscaler", SimulationModule, folder)
	}
	return Code{Descriptor: descriptor, Files: files}, nil
}
