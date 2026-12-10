package ui

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func chooseSMBTestItem(t *testing.T, a *App, name string) {
	t.Helper()
	if a.Form == nil {
		t.Fatalf("no list for %q: %s", name, a.Status)
	}
	for i, choice := range a.Form.Choice {
		if strings.EqualFold(choice, name) {
			a.Form.Focus = i
			a.key(Message{Key: "Enter"})
			return
		}
	}
	t.Fatalf("missing %q in %v", name, a.Form.Choice)
}

// The optional server executable takes the portable-smb-server flags and
// supports SRVSVC share enumeration. It only serves temporary directories
// on loopback and is stopped even if an assertion fails.
func TestSMBConnectionWorkflow(t *testing.T) {
	server := os.Getenv("FARSHMAC_SMB_TEST_SERVER")
	if server == "" {
		t.Skip("set FARSHMAC_SMB_TEST_SERVER to an SMB test server with SRVSVC support")
	}
	t.Setenv("HOME", t.TempDir())
	team, public := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(team, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(team, "other"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(team, "docs", "sample.txt"), []byte("SMB data"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	const user, password = "test", "farshmac-test-secret"
	log, err := os.Create(filepath.Join(t.TempDir(), "smb.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(server, "-ip", "127.0.0.1", "-port", port, "-user", user, "-pass", password,
		"-folder", team, "-share", "Team", "-folder", public, "-share", "Public")
	cmd.Stdout, cmd.Stderr = log, log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if t.Failed() {
			b, _ := os.ReadFile(log.Name())
			t.Logf("SMB server: %s", b)
		}
	})
	for until := time.Now().Add(5 * time.Second); ; {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(until) {
			t.Fatalf("SMB server did not start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	left, right := t.TempDir(), t.TempDir()
	a, err := New(left, right)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if !a.closed {
			a.Close()
		}
	}()
	a.Panels[1].Hidden = true
	a.key(Message{Key: "F2", Alt: true})
	chooseSMBTestItem(t, a, "SMB connections…")
	chooseSMBTestItem(t, a, "New SMB connection…")
	a.Form.Fields[0].Value, a.Form.Fields[1].Value, a.Form.Fields[2].Value = address, user, password
	a.key(Message{Key: "Enter"})
	waitNetwork(t, a)
	if a.Form == nil || a.Form.Title != "SMB shares" {
		t.Fatalf("share discovery failed: %s", a.Status)
	}
	if len(a.Form.Choice) != 2 {
		t.Fatalf("expected two disk shares, got %q", a.Form.Choice)
	}
	chooseSMBTestItem(t, a, "Team")
	waitNetwork(t, a)
	p := &a.Panels[1]
	if p.Remote == nil || !strings.EqualFold(p.Remote.Share, "Team") || p.Path != "/" || p.Hidden {
		t.Fatalf("Team share is not open: %s", a.Status)
	}
	selectEntry(t, p, "docs")
	a.key(Message{Key: "Enter"})
	waitNetwork(t, a)
	selectEntry(t, p, "sample.txt")
	a.key(Message{Key: "F6", Shift: true})
	submitTransferDestination(t, a, "renamed.txt")
	waitNetwork(t, a)
	if a.Form != nil {
		t.Fatalf("SMB rename failed: %s (%s)", a.Form.Message, a.Status)
	}
	selectEntry(t, p, "renamed.txt")
	a.Settings.CopyPermissions, a.Settings.CopyAttributes = false, false
	a.key(Message{Key: "F5"})
	a.key(Message{Key: "Enter"})
	waitNetwork(t, a)
	if got, err := os.ReadFile(filepath.Join(left, "renamed.txt")); err != nil || string(got) != "SMB data" {
		t.Fatalf("SMB copy = %q, %v (%s)", got, err, a.Status)
	}
	label := p.Remote.Label()
	share := p.Remote.Share
	a.Close()

	for _, name := range []string{profilesPath(), recentConnectionsPath()} {
		data, err := os.ReadFile(name)
		if err != nil || !bytes.Contains(data, []byte(share)) || bytes.Contains(data, []byte(password)) {
			t.Fatalf("SMB connection settings were not stored safely: %s (%v)", name, err)
		}
	}
	b, err := New(left, right)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	b.key(Message{Key: "F1", Alt: true})
	chooseSMBTestItem(t, b, label)
	if b.Form == nil || b.Form.Title != "SMB connection" || b.Form.Focus != 2 || b.Form.Fields[2].Value != "" {
		t.Fatal("saved SMB share must request the password after restart")
	}
	b.Form.Fields[2].Value = password
	b.key(Message{Key: "Enter"})
	waitNetwork(t, b)
	reopened := &b.Panels[0]
	if reopened.Remote == nil || reopened.Path != "/docs" || filepath.Base(reopened.Current()) != "renamed.txt" {
		t.Fatalf("last SMB folder and cursor were not restored: %s (%s)", reopened.Path, b.Status)
	}
	if err := os.WriteFile(filepath.Join(right, "upload.txt"), []byte("upload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.Panels[1].Load(right); err != nil {
		t.Fatal(err)
	}
	b.key(Message{Key: "Tab"})
	selectEntry(t, &b.Panels[1], "upload.txt")
	b.Settings.CopyPermissions, b.Settings.CopyAttributes = false, false
	b.key(Message{Key: "F5"})
	b.key(Message{Key: "Enter"})
	waitNetwork(t, b)
	if got, err := os.ReadFile(filepath.Join(team, "docs", "upload.txt")); err != nil || string(got) != "upload" {
		t.Fatalf("SMB upload = %q, %v (%s)", got, err, b.Status)
	}

	b.key(Message{Key: "F2", Alt: true})
	chooseSMBTestItem(t, b, "SMB connections…")
	chooseSMBTestItem(t, b, "New SMB connection…")
	b.Form.Fields[0].Value = "smb://" + address + "/" + share + "/other"
	b.Form.Fields[1].Value, b.Form.Fields[2].Value = user, password
	b.key(Message{Key: "Enter"})
	waitNetwork(t, b)
	if p := &b.Panels[1]; b.Form != nil || p.Remote == nil || p.Path != "/other" {
		t.Fatalf("direct SMB address did not open /other: %s (%s)", p.Path, b.Status)
	}
}
