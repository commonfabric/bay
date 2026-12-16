package quota

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/commonfabric/bay/internal/git"
)

// nonAlnum matches the characters that Claude replaces with '-' in a
// project's path to name the project's folder under a login's projects
// folder: every character other than a letter or digit.
var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// maxProjectFolderName is the longest project folder name Claude uses
// unchanged. Longer names are shortened by Claude in a way bay does not
// repeat.
const maxProjectFolderName = 200

// memoryProject is the folder whose memories a session in cwd uses: the
// main checkout of cwd's git repository, so that every worktree of one
// repository shares them, or cwd outside a repository.
func memoryProject(cwd string) string {
	out, err := git.Command(context.Background(), "-C", cwd, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return cwd
	}
	common := strings.TrimSpace(string(out))
	if filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return cwd
}

// SharedMemory returns the memory folder that a session of the Claude
// login in folder login, working in cwd, is to use so that it shares the
// memories of the login in folder main: main's memory folder for the
// project of cwd. Claude takes it as its autoMemoryDirectory setting.
// Claude does not write through a link to a folder outside the login, so
// the folder is named in the setting and not linked. The memories the
// login kept in its own folder for the project are moved into main's
// first, and the login's folder is removed. A memory whose file name main
// also has, with other contents, is kept under a new name. The lines of
// the login's MEMORY.md index that main's does not have are added to it.
// It returns "" when login is main, or when the project's folder name is
// longer than Claude uses unchanged.
func SharedMemory(login, main, cwd string) (string, error) {
	if filepath.Clean(login) == filepath.Clean(main) {
		return "", nil
	}
	name := nonAlnum.ReplaceAllString(memoryProject(cwd), "-")
	if len(name) > maxProjectFolderName {
		return "", nil
	}
	target := filepath.Join(main, "projects", name, "memory")
	own := filepath.Join(login, "projects", name, "memory")
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", err
	}
	info, err := os.Lstat(own)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return "", err
	case info.Mode()&os.ModeSymlink != 0:
		if err := os.Remove(own); err != nil {
			return "", err
		}
	case info.IsDir():
		// Move the folder aside first, so that a session still writing to
		// it does not write into a folder that is being emptied.
		aside := own + ".merging"
		if err := os.Rename(own, aside); err != nil {
			return "", err
		}
		if err := mergeMemories(aside, target, filepath.Base(login)); err != nil {
			_ = os.Rename(aside, own)
			return "", err
		}
		if err := os.RemoveAll(aside); err != nil {
			return "", err
		}
	default:
		return "", fmt.Errorf("%s is not a folder", own)
	}
	return target, nil
}

// mergeMemories moves the memories in from into to. tag names the login
// they come from, for a memory that has to be renamed.
func mergeMemories(from, to, tag string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	renamed := map[string]string{}
	for _, e := range entries {
		if e.Name() == "MEMORY.md" {
			continue
		}
		src := filepath.Join(from, e.Name())
		dst := filepath.Join(to, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			if !e.IsDir() && sameContents(src, dst) {
				continue
			}
			dst = freeName(to, e.Name(), strings.TrimPrefix(tag, "."))
			renamed[e.Name()] = filepath.Base(dst)
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	index, err := os.ReadFile(filepath.Join(from, "MEMORY.md"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return mergeIndex(filepath.Join(to, "MEMORY.md"), index, renamed)
}

// mergeIndex adds to the index file at path the lines of index it does
// not have, with links to renamed memories changed to their new names.
func mergeIndex(path string, index []byte, renamed map[string]string) error {
	have, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	seen := map[string]bool{}
	for l := range strings.SplitSeq(string(have), "\n") {
		seen[strings.TrimSpace(l)] = true
	}
	var add bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(index))
	for sc.Scan() {
		l := sc.Text()
		for old, now := range renamed {
			l = strings.ReplaceAll(l, "("+old+")", "("+now+")")
		}
		if strings.TrimSpace(l) == "" || seen[strings.TrimSpace(l)] {
			continue
		}
		seen[strings.TrimSpace(l)] = true
		add.WriteString(l + "\n")
	}
	if add.Len() == 0 {
		return nil
	}
	out := have
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return os.WriteFile(path, append(out, add.Bytes()...), 0o644)
}

func sameContents(a, b string) bool {
	da, err1 := os.ReadFile(a)
	db, err2 := os.ReadFile(b)
	return err1 == nil && err2 == nil && bytes.Equal(da, db)
}

// freeName is a name in dir for a file called name, with tag before its
// extension and a number after it when that is taken too.
func freeName(dir, name, tag string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ {
		n := base + "-" + tag + ext
		if i > 1 {
			n = fmt.Sprintf("%s-%s-%d%s", base, tag, i, ext)
		}
		p := filepath.Join(dir, n)
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			return p
		}
	}
}
