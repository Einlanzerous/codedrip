// Package source is the git adapter: it reads an estate's repositories at a
// pinned SHA with git plumbing, never from a working tree, and runs the sync
// and drift pass that keeps the store's files and items honest.
package source

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/Einlanzerous/codedrip/internal/domain"
)

const (
	// maxFileSize skips files too large to be a useful excerpt.
	maxFileSize = 200 * 1024
	// binarySniff is how much of a blob is checked for a NUL byte.
	binarySniff = 8 * 1024

	gitTimeout   = 2 * time.Minute
	cloneTimeout = 10 * time.Minute
)

// alwaysExcluded paths never enter the store whatever the include globs say:
// they are where credentials live, and an excerpt is sent to models.
var alwaysExcluded = []string{"**/.env*", "**/*.pem", "**/*.key", "**/creds/**", "**/secrets/**"}

func isSecretPath(p string) bool {
	for _, g := range alwaysExcluded {
		if ok, _ := doublestar.Match(g, p); ok {
			return true
		}
	}
	return false
}

// FileEntry is one file of a tree that passed the filters.
type FileEntry struct {
	Path    string
	BlobSHA string
	Size    int64
}

// Repo is one source's repository: a mirror for a url source, the owner's own
// repository for a path source.
type Repo struct {
	spec domain.SourceSpec
	// gitArgs selects the repository. A path source is addressed with -C so a
	// working checkout and a bare repo both work; neither is ever written.
	gitArgs []string
	mirror  string
}

// NewRepo returns the repo for a source spec; mirrorDir is where a url source
// is mirrored.
func NewRepo(spec domain.SourceSpec, mirrorDir string) *Repo {
	r := &Repo{spec: spec}
	if spec.URL != "" {
		r.mirror = filepath.Join(mirrorDir, spec.ID+".git")
		r.gitArgs = []string{"--git-dir=" + r.mirror}
	} else {
		r.gitArgs = []string{"-C", spec.Path}
	}
	return r
}

// git runs one git command. Always an argument slice, never a shell; prompts
// are off so a missing credential fails instead of hanging; optional locks are
// off so reading a path source cannot write to it.
func (r *Repo) git(ctx context.Context, timeout time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	return runGit(ctx, timeout, stdin, append(append([]string{}, r.gitArgs...), args...)...)
}

func runGit(ctx context.Context, timeout time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("git %s: %w", firstVerb(args), ctx.Err())
		}
		return nil, fmt.Errorf("git %s: %w: %s", firstVerb(args), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// firstVerb is the git subcommand, skipping repository-selection options.
func firstVerb(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-C":
			i++
		case strings.HasPrefix(args[i], "-"):
		default:
			return args[i]
		}
	}
	return ""
}

// Update brings a url source's mirror up to date, cloning it the first time.
// A path source is never touched: there is nothing to do and nothing is run.
func (r *Repo) Update(ctx context.Context) error {
	if r.spec.URL == "" {
		return nil
	}
	if _, err := os.Stat(r.mirror); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(r.mirror), 0o700); err != nil {
			return err
		}
		_, err := runGit(ctx, cloneTimeout, nil, "clone", "--mirror", "--", r.spec.URL, r.mirror)
		return err
	}
	_, err := r.git(ctx, cloneTimeout, nil, "fetch", "--prune")
	return err
}

// Resolve returns the full 40-char commit SHA a pin names.
func (r *Repo) Resolve(ctx context.Context, pin string) (string, error) {
	out, err := r.git(ctx, gitTimeout, nil, "rev-parse", "--verify", "--end-of-options", pin+"^{commit}")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if len(sha) != 40 {
		return "", fmt.Errorf("git rev-parse: unexpected output %q", sha)
	}
	return sha, nil
}

// match reports whether a path passes the spec's include and exclude globs and
// is not an always-excluded secret path.
func (r *Repo) match(p string) bool {
	if isSecretPath(p) {
		return false
	}
	if len(r.spec.Include) > 0 && !matchAny(r.spec.Include, p) {
		return false
	}
	return !matchAny(r.spec.Exclude, p)
}

func matchAny(globs []string, p string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, p); ok {
			return true
		}
	}
	return false
}

// ListFiles returns the files of the tree at sha that pass the globs, are not
// over 200 KB and are not binary, sorted by path (ls-tree order).
func (r *Repo) ListFiles(ctx context.Context, sha string) ([]FileEntry, error) {
	out, err := r.git(ctx, gitTimeout, nil, "ls-tree", "-r", "-l", "-z", sha)
	if err != nil {
		return nil, err
	}
	var cand []FileEntry
	for _, rec := range bytes.Split(out, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, path, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok {
			return nil, fmt.Errorf("git ls-tree: malformed record %q", rec)
		}
		f := strings.Fields(string(meta)) // mode type sha size
		if len(f) != 4 || f[1] != "blob" || f[0] == "120000" {
			continue // submodules and symlinks are not files to quote
		}
		size, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil || size > maxFileSize {
			continue
		}
		p := string(path)
		if !r.match(p) {
			continue
		}
		cand = append(cand, FileEntry{Path: p, BlobSHA: f[2], Size: size})
	}
	return r.dropBinary(ctx, cand)
}

// dropBinary removes files with a NUL in their first 8 KB. One cat-file
// process answers for every candidate.
func (r *Repo) dropBinary(ctx context.Context, cand []FileEntry) ([]FileEntry, error) {
	if len(cand) == 0 {
		return nil, nil
	}
	var in bytes.Buffer
	for _, c := range cand {
		in.WriteString(c.BlobSHA + "\n")
	}
	out, err := r.git(ctx, gitTimeout, &in, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(out))
	kept := cand[:0]
	for _, c := range cand {
		hdr, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: short output: %w", err)
		}
		f := strings.Fields(hdr)
		if len(f) != 3 || f[1] != "blob" {
			return nil, fmt.Errorf("git cat-file: unexpected header %q", strings.TrimSpace(hdr))
		}
		n, err := strconv.Atoi(f[2])
		if err != nil {
			return nil, fmt.Errorf("git cat-file: bad size in %q", strings.TrimSpace(hdr))
		}
		body := make([]byte, n+1) // the content and its trailing newline
		if _, err := io.ReadFull(br, body); err != nil {
			return nil, fmt.Errorf("git cat-file: short content: %w", err)
		}
		if !bytes.Contains(body[:min(n, binarySniff)], []byte{0}) {
			kept = append(kept, c)
		}
	}
	return kept, nil
}

// ReadFile returns a file's content at a commit.
func (r *Repo) ReadFile(ctx context.Context, sha, path string) ([]byte, error) {
	return r.git(ctx, gitTimeout, nil, "cat-file", "blob", sha+":"+path)
}

// BlobSHA returns the git blob SHA of a path at a commit.
func (r *Repo) BlobSHA(ctx context.Context, sha, path string) (string, error) {
	out, err := r.git(ctx, gitTimeout, nil, "rev-parse", "--verify", "--end-of-options", sha+":"+path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Hit is one matching line of a grep.
type Hit struct {
	Path string
	Line int
	Text string
}

// Grep finds lines at sha containing any of the terms, ignoring case and
// treating terms as literals, in the listed files only. It stops after limit
// hits.
func (r *Repo) Grep(ctx context.Context, sha string, terms, paths []string, limit int) ([]Hit, error) {
	if len(terms) == 0 || len(paths) == 0 || limit <= 0 {
		return nil, nil
	}
	allowed := make(map[string]bool, len(paths))
	for _, p := range paths {
		allowed[p] = true
	}
	args := append(append([]string{}, r.gitArgs...), "grep", "-n", "-I", "-i", "-F", "-z", "--no-color")
	for _, t := range terms {
		args = append(args, "-e", t)
	}
	args = append(args, sha, "--")

	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// With -z a line is "<sha>:<path> NUL <line> NUL <text> LF".
	var hits []Hit
	br := bufio.NewReader(stdout)
	for len(hits) < limit {
		ref, err := br.ReadString(0)
		if err != nil {
			break
		}
		num, err := br.ReadString(0)
		if err != nil {
			break
		}
		text, err := br.ReadString('\n')
		if err != nil && text == "" {
			break
		}
		path := strings.TrimPrefix(strings.TrimSuffix(ref, "\x00"), sha+":")
		line, _ := strconv.Atoi(strings.TrimSuffix(num, "\x00"))
		if allowed[path] {
			hits = append(hits, Hit{Path: path, Line: line, Text: strings.TrimRight(text, "\r\n")})
		}
	}
	if len(hits) >= limit {
		cancel() // enough; stop git rather than drain a huge result
	}
	_, _ = io.Copy(io.Discard, stdout)
	err = cmd.Wait()
	var ee *exec.ExitError
	noMatch := errors.As(err, &ee) && ee.ExitCode() == 1
	if err != nil && len(hits) < limit && !noMatch {
		return nil, fmt.Errorf("git grep: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return hits, nil
}

// FileStat is the commit history of one file.
type FileStat struct {
	Commits      int
	AICommits    int
	LastCommitAt time.Time
}

// Stats is the commit history of a source at a commit.
type Stats struct {
	TotalCommits int
	AICommits    int
	Files        map[string]FileStat
}

// aiTrailer matches a Co-Authored-By trailer naming Claude or Anthropic's
// noreply address.
var aiTrailer = regexp.MustCompile(`(?im)^co-authored-by:.*(claude|noreply@anthropic\.com)`)

const (
	recSep   = "\x1e"
	fieldSep = "\x1f"
)

// CommitStats reads the whole history reachable from sha in one git log pass.
func (r *Repo) CommitStats(ctx context.Context, sha string) (Stats, error) {
	out, err := r.git(ctx, cloneTimeout, nil, "-c", "core.quotepath=false", "log",
		"--name-only", "--format="+recSep+"%H"+fieldSep+"%ct"+fieldSep+"%B"+fieldSep, sha, "--")
	if err != nil {
		return Stats{}, err
	}
	st := Stats{Files: map[string]FileStat{}}
	for _, rec := range strings.Split(string(out), recSep) {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		parts := strings.SplitN(rec, fieldSep, 4)
		if len(parts) != 4 {
			return Stats{}, fmt.Errorf("git log: malformed record %q", rec)
		}
		secs, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return Stats{}, fmt.Errorf("git log: bad timestamp %q", parts[1])
		}
		at := time.Unix(secs, 0).UTC()
		ai := aiTrailer.MatchString(parts[2])
		st.TotalCommits++
		if ai {
			st.AICommits++
		}
		for _, p := range strings.Split(parts[3], "\n") {
			if p == "" {
				continue
			}
			fs := st.Files[p]
			fs.Commits++
			if ai {
				fs.AICommits++
			}
			if at.After(fs.LastCommitAt) {
				fs.LastCommitAt = at
			}
			st.Files[p] = fs
		}
	}
	return st, nil
}
