package ui

import (
	"farshmac/internal/fsops"
	"farshmac/internal/remotefs"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

type folderSizeResult struct {
	Stale                   bool
	Bytes                   int64
	Files, Dirs, Unreadable int
	// privacyDenied counts unreadable entries refused by macOS privacy
	// protection (EPERM); it is not persisted in the size cache.
	privacyDenied int
}

func (p *Panel) entrySize(e Entry) int64 {
	if e.Dir {
		if s, ok := p.folderSizes[e.Name]; ok {
			return s.Bytes
		}
		return 0
	}
	if e.Info != nil {
		return e.Info.Size()
	}
	return 0
}
func (a *App) folderSize() { a.calculateFolderSizes(false) }

// showsSizeColumn matches drawPanel: only single-column file views have one.
func (p *Panel) showsSizeColumn() bool {
	return panelColumns(p) == 1 && p.View != "Tree panel"
}

// folderSizeFooter is the footer for views without a size column while the
// cursor is on a folder whose size was calculated.
func (p *Panel) folderSizeFooter(human bool) (string, bool) {
	if p.showsSizeColumn() || p.Cursor < 0 || p.Cursor >= len(p.Entries) {
		return "", false
	}
	e := p.Entries[p.Cursor]
	r, ok := p.folderSizes[e.Name]
	if !e.Dir || !ok {
		return "", false
	}
	return folderSizeLabel(r, human) + " in " + folderSizeName(e.Name), true
}

func folderSizeName(name string) string {
	if name == ".." {
		return "." // ".." is measured as the current folder
	}
	return name
}

func folderSizeLabel(r folderSizeResult, human bool) string {
	size := panelSizeLabel(r.Bytes, human)
	if r.Unreadable > 0 {
		size = ">=" + size
	}
	if r.Stale {
		size = "~" + size
	}
	return size
}
func (a *App) calculateFolderSizes(all bool) {
	if a.Busy || a.closed || !a.requireFilePanel() {
		return
	}
	index := a.Active
	p := &a.Panels[index]
	base := p.Path
	remote, archive := p.Remote, p.Archive
	endpoint := p.endpoint()
	sourceKey := p.sizeKey(base)
	if (p.Kube != nil || p.Docker != nil || p.AI != nil) && endpoint.Opener == nil {
		a.Status = "Choose a filesystem folder"
		return
	}
	var names []string
	for _, e := range p.Entries {
		if e.Dir && e.Name != ".." && (all || p.Marked[e.Name]) {
			names = append(names, e.Name)
		}
	}
	if len(names) == 0 && !all && len(p.Entries) > 0 && p.Entries[p.Cursor].Dir {
		names = []string{p.Entries[p.Cursor].Name}
	}
	if len(names) == 0 {
		return
	}
	a.backgroundProgress("Calculating folder sizes", func(o *fsops.Operation) (func(), error) {
		walk := fsops.WalkDir
		var remoteFS remotefs.FS
		if archive != nil {
			if err := archive.Check(); err != nil {
				return nil, err
			}
			walk = func(root string, o *fsops.Operation, visit fs.WalkDirFunc) error {
				return walkArchiveSizes(archive, root, o, visit)
			}
		} else if endpoint.Opener != nil {
			client, err := endpoint.Opener.Open(o.Context())
			if err != nil {
				return nil, err
			}
			defer client.Close()
			remoteFS = client
			walk = func(root string, o *fsops.Operation, visit fs.WalkDirFunc) error {
				return walkRemoteSizes(client, root, o, visit, 0, nil)
			}
		}
		workers := min(4, len(names))
		if remote != nil {
			workers = 1
		} // A remote protocol session is owned by one worker.
		var results map[string]folderSizeResult
		var stopped error
		if remoteFS != nil {
			results, stopped = measureRemoteFolders(base, names, o, remoteFS, walk)
		} else {
			results, stopped = measureFolders(base, names, o, walk, workers)
		}
		return func() {
			p := &a.Panels[index]
			if p.Path != base || p.Remote != remote || p.Archive != archive || p.sizeKey(base) != sourceKey {
				return
			}
			cache := make(map[string]folderSizeResult, len(p.folderSizes)+len(results))
			for name, r := range p.folderSizes {
				cache[name] = r
			}
			unreadable, denied := 0, 0
			for name, r := range results {
				cache[name] = r
				unreadable += r.Unreadable
				denied += r.privacyDenied
			}
			p.folderSizes = cache
			state := p.snapshot()
			p.sortEntries(p.Entries)
			for i, e := range p.Entries {
				if e.Name == state.CursorName {
					p.Cursor = i
				}
				if e.Name == state.TopName {
					p.Offset = i
				}
			}
			a.Status = fmt.Sprintf("Calculated %d folders", len(results))
			// Views without a size column show the measured folder here.
			if !p.showsSizeColumn() && p.Cursor < len(p.Entries) {
				name := p.Entries[p.Cursor].Name
				if r, ok := results[name]; ok {
					a.Status += fmt.Sprintf(" · %s: %s (%d files, %d dirs)", folderSizeName(name), folderSizeLabel(r, a.Settings.HumanReadableSizes), r.Files, r.Dirs)
				}
			}
			if unreadable > 0 {
				a.Status += fmt.Sprintf("; %d unreadable entries (>= means partial size)", unreadable)
				if denied == unreadable && remote == nil && archive == nil {
					a.Status += " · " + diskAccessHint
				}
			}
			if stopped != nil {
				a.Status += " · " + stopped.Error()
			}
		}, nil
	})
	if a.task != nil {
		a.task.applyCompleted = true
	}
}

func walkArchiveSizes(a *fsops.ArchiveIndex, root string, o *fsops.Operation, visit fs.WalkDirFunc) error {
	rel, ok := a.Relative(root)
	if !ok {
		return fmt.Errorf("outside archive")
	}
	var walk func(string) error
	walk = func(name string) error {
		if err := o.Check(); err != nil {
			return err
		}
		m := a.Members[name]
		if name == "." {
			m = fsops.ArchiveMember{Path: ".", FileMode: os.ModeDir}
		}
		if o.Ignored(m.Name()) {
			return nil
		}
		path := filepath.Join(a.Path, name)
		if err := visit(path, fs.FileInfoToDirEntry(m), nil); err != nil {
			return err
		}
		for _, child := range a.Children[name] {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(rel)
}
func walkRemoteSizes(f remotefs.FS, root string, o *fsops.Operation, visit fs.WalkDirFunc, depth int, info os.FileInfo) error {
	if err := o.Check(); err != nil {
		return err
	}
	if o.Ignored(root) {
		return nil
	}
	if depth > 128 {
		return visit(root, nil, fmt.Errorf("remote directory depth exceeds 128"))
	}
	var err error
	if info == nil {
		info, err = f.Lstat(root)
	}
	if err != nil {
		if e := o.Check(); e != nil {
			return e
		}
		return visit(root, nil, err)
	}
	d := fs.FileInfoToDirEntry(info)
	if err = visit(root, d, nil); err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	entries, err := f.ReadDir(root)
	if err != nil {
		if e := o.Check(); e != nil {
			return e
		}
		return visit(root, d, err)
	}
	if len(entries) > 100000 {
		return visit(root, d, fmt.Errorf("remote folder exceeds 100000 entries"))
	}
	for _, e := range entries {
		if e.Name() == "." || e.Name() == ".." {
			continue
		}
		if !remotefs.ValidName(e.Name()) {
			return fmt.Errorf("server returned an unsafe filename")
		}
		if err = walkRemoteSizes(f, filepath.Join(root, e.Name()), o, visit, depth+1, e); err != nil {
			return err
		}
	}
	return o.Check()
}

type sizeWalker func(string, *fsops.Operation, fs.WalkDirFunc) error

func measureFolder(root string, o *fsops.Operation, walk sizeWalker) (r folderSizeResult, err error) {
	var items, bytes int64
	last := root
	flush := func() { o.ScanProgress(last, items, bytes); items, bytes = 0, 0 }
	defer flush()
	err = walk(root, o, func(path string, d fs.DirEntry, e error) error {
		items++
		last = path
		if items >= 64 {
			flush()
		}
		if e != nil {
			r.Unreadable++
			if _, hint := describeReadError(path, e); hint != "" {
				r.privacyDenied++
			}
			return nil
		}
		if d.IsDir() {
			r.Dirs++
			return nil
		}
		info, e := d.Info()
		if e != nil {
			r.Unreadable++
			return nil
		}
		r.Files++
		r.Bytes += info.Size()
		bytes += info.Size()
		return nil
	})
	return
}
func measureFolders(base string, names []string, o *fsops.Operation, walk sizeWalker, workers int) (map[string]folderSizeResult, error) {
	type measured struct {
		name string
		size folderSizeResult
		err  error
	}
	workers = max(1, min(workers, len(names)))
	jobs := make(chan string)
	done := make(chan measured, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for name := range jobs {
				if o.Check() != nil {
					return
				}
				root := filepath.Join(base, name)
				if name == ".." {
					root = base
				}
				size, err := measureFolder(root, o, walk)
				done <- measured{name, size, err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, name := range names {
			select {
			case jobs <- name:
			case <-o.Context().Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(done) }()
	results := make(map[string]folderSizeResult, len(names))
	var stopped error
	for v := range done {
		if v.err != nil {
			if stopped == nil {
				stopped = v.err
			}
			continue
		}
		results[v.name] = v.size
	}
	if err := o.Check(); err != nil {
		stopped = err
	}
	return results, stopped
}
