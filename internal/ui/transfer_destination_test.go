package ui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"farshmac/internal/fsops"
	"farshmac/internal/remotefs"
	"farshmac/internal/testnet"
)

func transferTo(t *testing.T, a *App, key, destination string) {
	t.Helper()
	a.key(Message{Key: key})
	submitTransferDestination(t, a, destination)
}

func submitTransferDestination(t *testing.T, a *App, destination string) {
	t.Helper()
	switch {
	case a.Form != nil:
		a.Form.Fields[0].Value = destination
	case a.Dialog != nil:
		a.Dialog.Input = destination
	default:
		t.Fatal("no transfer dialog")
	}
	a.key(Message{Key: "Enter"})
}

func TestShiftMoveSelection(t *testing.T) {
	for _, destination := range []string{"..", "target", "target/", "absolute folder"} {
		t.Run(destination, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "source")
			target := filepath.Join(source, "target")
			if destination == ".." {
				target = root
			}
			if destination == "absolute folder" {
				target = t.TempDir()
			}
			if err := os.MkdirAll(filepath.Join(source, "folder"), 0700); err != nil {
				t.Fatal(err)
			}
			if destination == "target" {
				if err := os.Mkdir(target, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"file", "folder/child", "unmarked"} {
				if err := os.WriteFile(filepath.Join(source, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a, err := New(source, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			p := &a.Panels[0]
			a.Active = 0
			p.Marked = map[string]bool{"file": true, "folder": true}
			selectEntry(t, p, "unmarked")
			if destination == ".." {
				selectEntry(t, p, "..")
			}
			a.key(Message{Key: "F6", Shift: true})
			input := destination
			if destination == "absolute folder" {
				input = target
			}
			submitTransferDestination(t, a, input)
			waitWork(t, a)
			if a.Form != nil {
				t.Fatalf("unexpected dialog: %s", a.Form.Message)
			}
			for _, name := range []string{"file", "folder/child"} {
				if b, err := os.ReadFile(filepath.Join(target, name)); err != nil || string(b) != name {
					t.Fatalf("%s: %q, %v", name, b, err)
				}
				if _, err := os.Stat(filepath.Join(source, name)); !os.IsNotExist(err) {
					t.Fatalf("%s was not moved: %v", name, err)
				}
			}
			if _, err := os.Stat(filepath.Join(source, "unmarked")); err != nil || len(p.Marked) != 0 {
				t.Fatalf("unmarked item or selection changed incorrectly: %v, %v", err, p.Marked)
			}
		})
	}
}

func TestShiftMoveRejectsInvalidSelectionDestination(t *testing.T) {
	for _, tc := range []struct {
		destination, message string
	}{
		{".", "source and destination are the same"},
		{"z-folder", "destination is inside source"},
		{"z-folder/new/nested/", "destination is inside source"},
		{"alias", "destination is inside source"},
		{"another-target", "destination is inside source"},
		{"file-destination", "destination must be a directory"},
		{"missing", "destination must be a directory"},
	} {
		t.Run(tc.destination, func(t *testing.T) {
			root := t.TempDir()
			folder := filepath.Join(root, "z-folder")
			if err := os.Mkdir(filepath.Join(root, "another"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(folder, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(folder, filepath.Join(root, "alias")); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(root, "another-target")
			if err := os.Mkdir(other, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(folder, filepath.Join(other, "z-folder")); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"another-file", "file-destination", "z-folder/child"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a, err := New(root, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			p := &a.Panels[0]
			a.Active = 0
			p.Marked = map[string]bool{"z-folder": true, "another-file": true, "another": true}
			a.key(Message{Key: "F6", Shift: true})
			submitTransferDestination(t, a, tc.destination)
			waitWork(t, a)
			if a.Form == nil || !strings.Contains(a.Form.Message, tc.message) {
				t.Fatalf("expected %q, form=%+v status=%q", tc.message, a.Form, a.Status)
			}
			if len(p.Marked) != 3 {
				t.Fatalf("selection cleared on failure: %v", p.Marked)
			}
			for _, name := range []string{"another", "another-file", "z-folder/child"} {
				if _, err := os.Stat(filepath.Join(root, name)); err != nil {
					t.Fatalf("%s was moved: %v", name, err)
				}
			}
			if _, err := os.Stat(filepath.Join(folder, "new")); !os.IsNotExist(err) {
				t.Fatalf("invalid destination was created: %v", err)
			}
		})
	}
}

func TestShiftMoveRemoteSelection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := testnet.SFTP(t)
	f, err := c.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, dir := range []string{"/source", "/source/dir", "/target"} {
		if err = f.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
	}
	w, err := f.Create("/source/file")
	if err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := New(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.connectRemote(0, c)
	waitNetwork(t, a)
	for _, step := range []struct{ from, input, to string }{
		{"/source", "dir/new/", ""},
		{"/source", "..", "/"},
		{"/", "target", "/target"},
	} {
		p := &a.Panels[0]
		a.Active = 0
		if err = p.Load(step.from); err != nil {
			t.Fatal(err)
		}
		waitNetwork(t, a)
		p.Marked = map[string]bool{"dir": true, "file": true}
		if step.from == "/" {
			selectEntry(t, p, "target")
		} else {
			selectEntry(t, p, "..")
		}
		a.key(Message{Key: "F6", Shift: true})
		submitTransferDestination(t, a, step.input)
		waitNetwork(t, a)
		if step.to == "" {
			if a.Form == nil || !strings.Contains(a.Form.Message, "destination is inside source") {
				t.Fatalf("expected invalid destination error: %+v", a.Form)
			}
			if _, err = f.Lstat("/source/dir/new"); !os.IsNotExist(err) {
				t.Fatalf("invalid destination was created: %v", err)
			}
			a.key(Message{Key: "Escape"})
			continue
		}
		if a.Form != nil {
			t.Fatalf("unexpected dialog: %s", a.Form.Message)
		}
		for _, name := range []string{"dir", "file"} {
			if _, err = f.Lstat(filepath.Join(step.to, name)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if _, err = f.Lstat(filepath.Join(step.from, name)); !os.IsNotExist(err) {
				t.Fatalf("%s was not moved: %v", name, err)
			}
		}
	}
}

func TestRemoteDestinationRejectsTilde(t *testing.T) {
	left := t.TempDir()
	if err := os.WriteFile(filepath.Join(left, "file"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := New(left, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.Panels[1].Remote = &remotefs.Config{Protocol: "sftp", Host: "example.invalid", Port: 22, Directory: "/"}
	a.Panels[1].Path = "/"
	for _, input := range []string{"~/dir", "~", "~user/dir"} {
		a.Status = ""
		selectEntry(t, &a.Panels[0], "file")
		transferTo(t, a, "F5", input)
		if a.Busy || a.Status != remoteTildeStatus {
			t.Fatalf("%q: busy=%v status=%q", input, a.Busy, a.Status)
		}
	}
}

func TestTrailingSlashCreatesContainer(t *testing.T) {
	for _, key := range []string{"F5", "F6"} {
		t.Run(key, func(t *testing.T) {
			left, right := t.TempDir(), t.TempDir()
			for _, name := range []string{"one", "two", "three"} {
				if err := os.WriteFile(filepath.Join(left, name), []byte(name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			a, err := New(left, right)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			selectEntry(t, &a.Panels[0], "one")
			transferTo(t, a, key, filepath.Join(right, "single")+"/")
			waitWork(t, a)
			a.Panels[0].Marked = map[string]bool{"two": true, "three": true}
			transferTo(t, a, key, filepath.Join(right, "nested", "many")+"/")
			waitWork(t, a)
			for _, path := range []string{"single/one", "nested/many/two", "nested/many/three"} {
				if b, err := os.ReadFile(filepath.Join(right, path)); err != nil || string(b) != filepath.Base(path) {
					t.Fatalf("%s: %q %v status %s form %+v", path, b, err, a.Status, a.Form)
				}
			}
			// A trailing slash on an existing file is an error, never an overwrite.
			if err := os.WriteFile(filepath.Join(left, "four"), []byte("four"), 0600); err != nil {
				t.Fatal(err)
			}
			a.refresh()
			selectEntry(t, &a.Panels[0], "four")
			transferTo(t, a, key, filepath.Join(right, "single", "one")+"/")
			waitWork(t, a)
			if b, err := os.ReadFile(filepath.Join(right, "single", "one")); err != nil || string(b) != "one" {
				t.Fatal("existing file changed", err)
			}
		})
	}
}

func TestCopyOntoItselfMessages(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	a, err := New(root, root)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	selectEntry(t, &a.Panels[0], "file")
	a.key(Message{Key: "F5"})
	a.key(Message{Key: "Enter"}) // Both panels show the same folder: the suggestion is the file itself.
	if a.Busy || a.Form != nil || a.Status != "cannot copy a file onto itself: "+filepath.Join(root, "file") {
		t.Fatalf("busy=%v form=%+v status=%q", a.Busy, a.Form, a.Status)
	}
	selectEntry(t, &a.Panels[0], "dir")
	a.key(Message{Key: "F5"})
	a.key(Message{Key: "Enter"})
	waitWork(t, a)
	if a.Form == nil || !strings.Contains(a.Form.Message, "destination is inside source") {
		t.Fatalf("folder onto itself: form=%+v status=%q", a.Form, a.Status)
	}
}

func TestRemoteCopyOntoItselfMessage(t *testing.T) {
	c := testnet.SFTP(t)
	f, err := c.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w, err := f.Create("/file")
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	o := fsops.NewOperation("Copy")
	defer o.Cancel()
	end := remotefs.RemoteEndpoint(&c)
	err = remotefs.Copy(end, end, []remotefs.Pair{{Source: "/file", Destination: "/file"}}, remotefs.CopyOptions{Workers: 1}, o)
	if err == nil || !strings.Contains(err.Error(), "cannot copy a file onto itself: /file") {
		t.Fatal(err)
	}
}

func TestTrailingSlashCreatesRemoteContainer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := testnet.SFTP(t)
	local := t.TempDir()
	if err := os.WriteFile(filepath.Join(local, "one"), []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	a, err := New(local, local)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.connectRemote(1, c)
	waitNetwork(t, a)
	selectEntry(t, &a.Panels[0], "one")
	transferTo(t, a, "F5", "/backup/")
	waitNetwork(t, a)
	f, err := c.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := f.Open("/backup/one")
	if err != nil {
		t.Fatal(err, a.Status)
	}
	defer r.Close()
	if b, err := io.ReadAll(r); err != nil || string(b) != "one" {
		t.Fatalf("%q %v", b, err)
	}
}
