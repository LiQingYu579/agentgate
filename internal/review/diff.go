package review

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	maxDiffFiles  = 250
	maxDiffOutput = 256 << 10
)

var ErrDiffUnavailable = errors.New("仓库里找不到这次交付或比较起点")
var ErrDiffFile = errors.New("找不到这个改动文件")

type DiffFile struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

type SubmissionDiff struct {
	Base      string     `json:"base,omitempty"`
	Revision  string     `json:"revision"`
	Files     []DiffFile `json:"files"`
	Patch     string     `json:"patch,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	Previous  string     `json:"previous,omitempty"`
}

func (r *Runner) ParentRevision(ctx context.Context, revision string) (string, error) {
	if !validRevision.MatchString(revision) {
		return "", ErrDiffUnavailable
	}
	data, err := git(ctx, r.Repo, "rev-list", "--parents", "-n", "1", revision)
	fields := strings.Fields(string(data))
	if len(fields) > 1 {
		return fields[1], err
	}
	return "", err
}

// Changes uses immutable, server-selected Git objects. A nil fileIndex lists
// files without loading patches. The selected file is resolved from that list.
func (r *Runner) Changes(ctx context.Context, base, revision string, fileIndex *int) (SubmissionDiff, error) {
	if !r.HasRevision(ctx, revision) || (base != "" && !r.HasRevision(ctx, base)) {
		return SubmissionDiff{}, ErrDiffUnavailable
	}
	if base == "" {
		var err error
		base, err = r.ParentRevision(ctx, revision)
		if err != nil {
			return SubmissionDiff{}, err
		}
	}
	args := []string{"--literal-pathspecs", "-c", "core.quotePath=false", "diff-tree",
		"--root", "--no-commit-id", "-r", "--no-ext-diff", "--no-textconv", "--no-color",
		"--find-renames", "--submodule=short"}
	commits := []string{revision}
	if base != "" {
		commits = []string{base, revision}
	}
	listArgs := append(append(append([]string{}, args...), "--numstat", "-z"), commits...)
	data, limited, err := r.readDiff(ctx, listArgs...)
	if err != nil {
		return SubmissionDiff{}, err
	}
	files, extra := diffFiles(data)
	result := SubmissionDiff{Base: base, Revision: revision, Files: files, Truncated: limited || extra}
	if fileIndex == nil {
		return result, nil
	}
	if *fileIndex < 0 || *fileIndex >= len(files) {
		return SubmissionDiff{}, ErrDiffFile
	}
	file := files[*fileIndex]
	result.Files = []DiffFile{file}
	result.Truncated = false
	if file.Binary {
		return result, nil
	}
	patchArgs := append(append(append([]string{}, args...), "--patch", "--unified=3"), commits...)
	patchArgs = append(patchArgs, "--", file.Path)
	if file.OldPath != "" {
		patchArgs = append(patchArgs, file.OldPath)
	}
	patch, limited, err := r.readDiff(ctx, patchArgs...)
	if err != nil {
		return SubmissionDiff{}, err
	}
	if limited {
		// Avoid sending an incomplete code line or a partial UTF-8 sequence.
		if last := bytes.LastIndexByte(patch, '\n'); last >= 0 {
			patch = patch[:last+1]
		} else {
			patch = nil
		}
	}
	result.Patch, result.Truncated = string(patch), limited
	return result, nil
}

func diffFiles(data []byte) ([]DiffFile, bool) {
	files := []DiffFile{}
	for len(data) != 0 {
		if len(files) == maxDiffFiles {
			return files, true
		}
		record, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			return files, true
		}
		fields := bytes.SplitN(record, []byte{'\t'}, 3)
		if len(fields) != 3 {
			return files, true
		}
		file := DiffFile{Path: string(fields[2])}
		if file.Path == "" {
			var oldPath, newPath []byte
			oldPath, rest, ok = bytes.Cut(rest, []byte{0})
			if !ok {
				return files, true
			}
			newPath, rest, ok = bytes.Cut(rest, []byte{0})
			if !ok {
				return files, true
			}
			file.OldPath, file.Path = string(oldPath), string(newPath)
		}
		file.Binary = string(fields[0]) == "-"
		file.Added, _ = strconv.Atoi(string(fields[0]))
		file.Deleted, _ = strconv.Atoi(string(fields[1]))
		files = append(files, file)
		data = rest
	}
	return files, false
}

type diffOutput struct {
	buf     bytes.Buffer
	limited bool
}

func (w *diffOutput) Write(p []byte) (int, error) {
	left := maxDiffOutput - w.buf.Len()
	if len(p) > left {
		w.limited = true
		n, _ := w.buf.Write(p[:left])
		return n, io.ErrShortWrite
	}
	return w.buf.Write(p)
}

func (r *Runner) readDiff(ctx context.Context, args ...string) ([]byte, bool, error) {
	out := &diffOutput{}
	cmd := gitCommand(ctx, r.Repo, args...)
	cmd.Stdout = out
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil && !out.limited {
		return nil, false, err
	}
	return out.buf.Bytes(), out.limited, nil
}
