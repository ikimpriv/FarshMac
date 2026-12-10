package remotefs

import (
	"testing"
)

func TestSMBURLSeparatesShareAndFolder(t *testing.T) {
	for _, tc := range []struct {
		address, share, folder string
		port                   int
	}{
		{"smb://nas", "", "/", 445},
		{"smb://nas/", "", "/", 445},
		{"smb://nas/Shared%20Files", "Shared Files", "/", 445},
		{"smb://[::1]:1445/Team/docs", "Team", "/docs", 1445},
		{"smb://nas/Team/../docs", "Team", "/docs", 445},
	} {
		t.Run(tc.address, func(t *testing.T) {
			c, err := Parse(tc.address, "WORKGROUP\\test")
			if err != nil {
				t.Fatal(err)
			}
			if c.Protocol != "smb" || c.Share != tc.share || c.Directory != tc.folder || c.Port != tc.port {
				t.Fatalf("unexpected config: %+v", c)
			}
			roundTrip, err := Parse(c.ServerURL(), c.User)
			if err != nil || roundTrip.Label() != c.Label() || roundTrip.Directory != c.Directory {
				t.Fatalf("SMB URL did not round trip: %s, %v", c.ServerURL(), err)
			}
		})
	}
	for _, address := range []string{"smb://user:secret@nas/share", "smb://nas/..", "smb://nas/%5Creplaced", "smb://nas/team/file:stream", "smb://nas//share"} {
		if _, err := Parse(address, ""); err == nil {
			t.Fatalf("accepted invalid SMB URL %s", address)
		}
	}
	a, _ := Parse("smb://nas/one", "test")
	b, _ := Parse("smb://nas/two", "test")
	if RemoteEndpoint(&a).Same(RemoteEndpoint(&b)) {
		t.Fatal("different shares must never share the same rename endpoint")
	}
}
