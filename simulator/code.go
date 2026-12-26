package simulator

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// codeModule is the file of the build context that lets the simulator run an autoscaler.
const codeModule = "kubephos_simulation.py"

const (
	codeFiles = 500
	codeLimit = 4 << 20
)

// ReadCode returns the Python code of an autoscaler, by path relative to folder, the build
// context inside the checked out repository.
func ReadCode(repository, folder string) (map[string]string, error) {
	// A root never follows a symbolic link out of the repository.
	root, err := os.OpenRoot(repository)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, size := map[string]string{}, 0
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
		return nil, err
	}
	if _, ok := files[codeModule]; !ok {
		return nil, fmt.Errorf("the repository has no %s in %s, which tells the simulator how to run the autoscaler", codeModule, folder)
	}
	return files, nil
}
