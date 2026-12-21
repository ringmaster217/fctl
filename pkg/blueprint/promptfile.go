package blueprint

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// PathProblem says why a {file} prompt path cannot be used.
type PathProblem uint8

const (
	// PathOK is a relative path that stays inside the factory root.
	PathOK PathProblem = iota
	// PathAbsolute is an absolute path: "/x", "\x" or a drive letter such as "C:".
	PathAbsolute
	// PathEscapes is a relative path whose cleaned form leaves the root with "..".
	PathEscapes
)

// CleanPromptPath checks p, a leaf prompt's {file} value, which SPEC §5.3
// makes relative to the factory root with "/" separators. It returns the
// path.Clean form ("./stages/a.md" -> "stages/a.md") and any problem. A
// backslash is an ordinary file-name character except as the first byte.
func CleanPromptPath(p string) (string, PathProblem) {
	if isAbsPath(p) {
		return p, PathAbsolute
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return c, PathEscapes
	}
	return c, PathOK
}

func isAbsPath(p string) bool {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) {
		return true
	}
	return len(p) >= 2 && p[1] == ':' && ('a' <= p[0] && p[0] <= 'z' || 'A' <= p[0] && p[0] <= 'Z')
}

// FileState is what StatPromptFile found.
type FileState uint8

const (
	// FileRegular is an existing regular file.
	FileRegular FileState = iota
	// FileMissing means some component does not exist, or a non-final component is not a directory.
	FileMissing
	// FileIsDir is a directory.
	FileIsDir
	// FileSymlink means a component is a symlink, which fctl never follows.
	FileSymlink
	// FileNotRegular is a device, socket, FIFO or other special file.
	FileNotRegular
	// FileUnreadable means Lstat failed for another reason (Err holds it).
	FileUnreadable
)

// PromptFile is the result of StatPromptFile. x-fctl {file} scripts are
// looked up the same way.
type PromptFile struct {
	State   FileState
	Symlink string      // FileSymlink: the slash-separated prefix of the path that is a symlink
	Err     error       // FileUnreadable: the underlying error, without the path
	Mode    fs.FileMode // FileRegular: the file's mode, for the executable bits
}

// Executable reports whether the file is a regular file with any executable
// bit set.
func (p PromptFile) Executable() bool { return p.State == FileRegular && p.Mode&0o111 != 0 }

// StatPromptFile looks up clean (a PathOK result of CleanPromptPath) under
// root without following symlinks: every component is checked with os.Lstat.
// root must already be free of symlinks, as Inventory.Root is.
func StatPromptFile(root, clean string) PromptFile {
	if clean == "." {
		return PromptFile{State: FileIsDir}
	}
	parts := strings.Split(clean, "/")
	cur := root
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return PromptFile{State: FileMissing}
		}
		if err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err // drop the absolute path so messages are machine-independent
			}
			return PromptFile{State: FileUnreadable, Err: err}
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return PromptFile{State: FileSymlink, Symlink: strings.Join(parts[:i+1], "/")}
		}
		if i < len(parts)-1 {
			if !fi.IsDir() {
				return PromptFile{State: FileMissing}
			}
			continue
		}
		switch {
		case fi.IsDir():
			return PromptFile{State: FileIsDir}
		case fi.Mode().IsRegular():
			return PromptFile{State: FileRegular, Mode: fi.Mode()}
		}
		return PromptFile{State: FileNotRegular}
	}
	return PromptFile{State: FileMissing} // unreachable: Split never returns an empty slice
}
