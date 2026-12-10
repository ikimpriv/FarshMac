package remotefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/cloudsoda/go-smb2"
)

type smbFS struct {
	share   *smb2.Share
	sockets *socketSet
	key     string
}

func validSMBShare(name string) bool {
	return ValidName(name) && !strings.ContainsAny(name, ":*?<>|\"")
}

// The SMB client takes share-relative names. In particular, native separators
// and alternate data stream syntax must not change the meaning of a UI path.
func smbPath(name string) (string, error) {
	if err := SafePath(name); err != nil {
		return "", err
	}
	if strings.ContainsAny(name, "\\:*?<>|\"") {
		return "", fmt.Errorf("path contains an SMB reserved character: %s", name)
	}
	return strings.TrimPrefix(path.Clean("/"+name), "/"), nil
}

func (c Config) smbSession(ctx context.Context) (*smb2.Session, *socketSet, error) {
	user, domain := c.User, ""
	if prefix, account, ok := strings.Cut(user, "\\"); ok {
		user, domain = account, prefix
		if user == "" || domain == "" || strings.ContainsRune(user, '\\') {
			return nil, nil, fmt.Errorf("enter an SMB user or DOMAIN\\user")
		}
	}
	if user == "" && c.Password != "" {
		return nil, nil, fmt.Errorf("enter a user for password authentication")
	}
	sockets := newSockets(ctx)
	conn, err := sockets.dial(ctx, "tcp", c.Address())
	if err != nil {
		sockets.finish()
		return nil, nil, err
	}
	dialer := smb2.Dialer{
		Negotiator: smb2.Negotiator{RequireMessageSigning: user != ""},
		Initiator:  &smb2.NTLMInitiator{User: user, Domain: domain, Password: c.Password},
	}
	setup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	session, err := dialer.DialConn(setup, conn, c.Host)
	if err != nil {
		sockets.finish()
		return nil, nil, err
	}
	return session.WithContext(ctx), sockets, nil
}

func (c Config) SMBShares(ctx context.Context) ([]string, error) {
	session, sockets, err := c.smbSession(ctx)
	if err != nil {
		return nil, err
	}
	defer sockets.finish()
	shares, err := session.ListShares()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(shares))
	for _, share := range shares {
		if share.Type() == smb2.ShareTypeDiskTree && !share.IsSpecial() && !strings.EqualFold(share.Name, "IPC$") && validSMBShare(share.Name) {
			names = append(names, share.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (c Config) dialSMB(ctx context.Context) (FS, error) {
	if !validSMBShare(c.Share) {
		return nil, fmt.Errorf("choose an SMB share")
	}
	session, sockets, err := c.smbSession(ctx)
	if err != nil {
		return nil, err
	}
	// The library's Mount method sends SMB TREE_CONNECT on this connection.
	share, err := session.Mount(c.Share)
	if err != nil {
		sockets.finish()
		return nil, err
	}
	return &smbFS{share.WithContext(ctx), sockets, "smb:" + sockets.identity() + "/" + strings.ToLower(c.Share)}, nil
}

func (f *smbFS) Identity() string { return f.key }
func (f *smbFS) Close() error     { f.sockets.finish(); return nil }

func (f *smbFS) Canonical(name string) (string, error) {
	name, err := smbPath(name)
	if err != nil {
		return "", err
	}
	file, err := f.share.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	return path.Clean("/" + strings.ReplaceAll(file.Name(), "\\", "/")), nil
}

func (f *smbFS) ReadDir(name string) ([]os.FileInfo, error) {
	name, err := smbPath(name)
	if err != nil {
		return nil, err
	}
	dir, err := f.share.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var entries []os.FileInfo
	for {
		batch, err := dir.Readdir(512)
		if len(entries)+len(batch) > 100000 {
			return nil, fmt.Errorf("SMB directory contains more than 100,000 entries")
		}
		entries = append(entries, batch...)
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (f *smbFS) Lstat(name string) (os.FileInfo, error) {
	return smbStat(name, f.share.Lstat)
}

func (f *smbFS) Stat(name string) (os.FileInfo, error) {
	return smbStat(name, f.share.Stat)
}

func smbStat(name string, stat func(string) (os.FileInfo, error)) (os.FileInfo, error) {
	wireName, err := smbPath(name)
	if err != nil {
		return nil, err
	}
	info, err := stat(wireName)
	var response *smb2.ResponseError
	// Some servers use STATUS_NO_SUCH_FILE instead of OBJECT_NAME_NOT_FOUND.
	if errors.As(err, &response) && response.Code == 0xc000000f {
		return nil, &os.PathError{Op: "stat", Path: name, Err: os.ErrNotExist}
	}
	return info, err
}

func (f *smbFS) Open(name string) (io.ReadCloser, error) {
	name, err := smbPath(name)
	if err != nil {
		return nil, err
	}
	return f.share.Open(name)
}

func (f *smbFS) Create(name string) (io.WriteCloser, error) {
	name, err := smbPath(name)
	if err != nil {
		return nil, err
	}
	return f.share.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
}

func (f *smbFS) Mkdir(name string) error {
	name, err := smbPath(name)
	if err != nil {
		return err
	}
	if name == "" {
		return os.ErrExist
	}
	return f.share.Mkdir(name, 0777)
}

func (f *smbFS) Remove(name string, _ bool) error {
	name, err := smbPath(name)
	if err != nil {
		return err
	}
	if name == "" {
		return fmt.Errorf("cannot remove the SMB share root")
	}
	return f.share.Remove(name)
}

func (f *smbFS) Rename(from, to string) error {
	src, err := smbPath(from)
	if err != nil {
		return err
	}
	dst, err := smbPath(to)
	if err != nil {
		return err
	}
	if src == "" || dst == "" {
		return fmt.Errorf("cannot rename the SMB share root")
	}
	return f.share.Rename(src, dst)
}

func (f *smbFS) Chmod(name string, mode os.FileMode) error {
	name, err := smbPath(name)
	if err != nil {
		return err
	}
	return f.share.Chmod(name, mode) // Changes only the SMB read-only attribute.
}

func (f *smbFS) Chtimes(name string, t time.Time) error {
	name, err := smbPath(name)
	if err != nil {
		return err
	}
	return f.share.Chtimes(name, t, t)
}

func (f *smbFS) Readlink(name string) (string, error) {
	name, err := smbPath(name)
	if err != nil {
		return "", err
	}
	target, err := f.share.Readlink(name)
	return strings.ReplaceAll(target, "\\", "/"), err
}

func (f *smbFS) Symlink(target, name string) error {
	name, err := smbPath(name)
	if err != nil {
		return err
	}
	if _, err = smbPath(target); err != nil {
		return err
	}
	if target == "" || strings.HasPrefix(target, "//") {
		return fmt.Errorf("SMB symbolic link target must be inside the share")
	}
	return f.share.Symlink(target, name)
}
