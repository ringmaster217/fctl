package sandbox

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
)

// File is one entry of a tar stream built by Tar.
type File struct {
	Path string // relative, slash-separated; a trailing slash makes a directory
	Data []byte
	Mode int64 // 0 means 0644 for files, 0755 for directories
}

// Tar builds a tar stream of files, owned by the sandbox user, with parent
// directories added as needed. Entries are written in path order.
func Tar(files []File) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	dirs := map[string]bool{}
	mtime := time.Unix(0, 0)
	addDir := func(p string, mode int64) error {
		if p == "." || p == "" || dirs[p] {
			return nil
		}
		dirs[p] = true
		if mode == 0 {
			mode = 0o755
		}
		return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: p + "/", Mode: mode, Uid: UID, Gid: GID, ModTime: mtime})
	}
	sorted := slices.Clone(files)
	slices.SortFunc(sorted, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	for _, f := range sorted {
		p := path.Clean(strings.TrimPrefix(f.Path, "/"))
		if strings.HasPrefix(p, "../") || p == ".." {
			return nil, fmt.Errorf("sandbox: tar path %q escapes the destination", f.Path)
		}
		var parents []string
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			parents = append(parents, d)
		}
		for _, d := range slices.Backward(parents) {
			if err := addDir(d, 0); err != nil {
				return nil, err
			}
		}
		if strings.HasSuffix(f.Path, "/") {
			if err := addDir(p, f.Mode); err != nil {
				return nil, err
			}
			continue
		}
		mode := f.Mode
		if mode == 0 {
			mode = 0o644
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: mode, Size: int64(len(f.Data)), Uid: UID, Gid: GID, ModTime: mtime}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// ErrNotInArchive is returned (wrapped) by ReadTarFile when no entry matches.
var ErrNotInArchive = errors.New("file not in archive")

// ReadTarFile returns the contents of the regular file named name (or, when
// name is "", the first regular file) in a tar stream, reading at most limit
// bytes (limit <= 0 means no limit). It closes rc.
func ReadTarFile(rc io.ReadCloser, name string, limit int64) ([]byte, error) {
	defer func() { _ = rc.Close() }()
	tr := tar.NewReader(rc)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: %s", ErrNotInArchive, name)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if name != "" && path.Clean(h.Name) != path.Clean(name) {
			continue
		}
		var r io.Reader = tr
		if limit > 0 {
			if h.Size > limit {
				return nil, fmt.Errorf("sandbox: %s is %d bytes, more than the %d allowed", h.Name, h.Size, limit)
			}
			r = io.LimitReader(tr, limit)
		}
		return io.ReadAll(r)
	}
}
