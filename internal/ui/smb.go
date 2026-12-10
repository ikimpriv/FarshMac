package ui

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"farshmac/internal/fsops"
	"farshmac/internal/remotefs"
)

func (a *App) smbConnections(index int) {
	a.Active = index
	a.loadConnectionProfiles()
	labels := []string{"New SMB connection…"}
	var profiles []remotefs.Config
	for _, c := range a.Settings.RemoteConnections {
		if c.Protocol == "smb" {
			profiles = append(profiles, c)
			labels = append(labels, c.Label()+strings.TrimSuffix(c.Directory, "/"))
		}
	}
	a.choose("SMB connections", labels, func(i int) {
		if i == 0 {
			a.smbConnectionForm(index, remotefs.Config{Protocol: "smb"}, nil, false, 0)
			return
		}
		a.openSavedSMB(index, profiles[i-1], nil)
	})
	menu := a.Form
	menu.OnKey = func(m Message) bool {
		i := menu.choiceIndex(menu.Focus)
		if (m.Key == "F8" || m.Key == "Delete") && i > 0 && i <= len(profiles) {
			a.confirmDeleteConnectionProfile(profiles[i-1], func() { a.smbConnections(index) })
			return true
		}
		return false
	}
}

func (a *App) openSavedSMB(index int, c remotefs.Config, requested *recentConnection) {
	if c.Password == "" && c.User != "" {
		password, known := a.smbPasswords[c.Label()]
		if !known {
			a.smbConnectionForm(index, c, requested, true, 2)
			return
		}
		c.Password = password
	}
	a.requestedRestore, a.restoreNextConnection = requested, true
	a.connectRemote(index, c)
}

func (a *App) smbConnectionForm(index int, c remotefs.Config, requested *recentConnection, restore bool, focus int) {
	a.requestedRestore, a.restoreNextConnection = nil, false
	address := ""
	if c.Host != "" {
		address = c.ServerURL()
	}
	a.form("SMB connection", []Field{
		{Label: "Server or smb://server/share/folder", Value: address},
		{Label: "User (DOMAIN\\user, or blank for guest)", Value: c.User},
		{Label: "Password (memory only)", Value: c.Password, Secret: true},
	}, func(fields []Field) {
		address := strings.TrimSpace(fields[0].Value)
		if !strings.Contains(address, "://") {
			address = "smb://" + address
		}
		config, err := remotefs.Parse(address, strings.TrimSpace(fields[1].Value))
		if err != nil {
			a.reopenForm(fields, 0, err.Error())
			return
		}
		if config.Protocol != "smb" {
			a.reopenForm(fields, 0, "Enter an SMB server address")
			return
		}
		config.Password = fields[2].Value
		a.requestedRestore = requested
		a.restoreNextConnection = config.Directory == "/" || (restore && config.Label() == c.Label() && config.Directory == c.Directory)
		a.connectRemote(index, config)
	})
	a.Form.Primary = "Connect"
	if focus > 0 && focus < len(a.Form.Fields) {
		a.Form.Focus = focus
		a.Form.Cursor = utf8.RuneCountInString(a.Form.Fields[focus].Value)
	}
}

func (a *App) discoverSMBShares(index int, c remotefs.Config) {
	requested := a.requestedRestore
	a.requestedRestore, a.restoreNextConnection = nil, false
	a.backgroundTask("Listing shares on "+c.Label(), func(o *fsops.Operation) (func(), func(), error) {
		names, err := c.SMBShares(o.Context())
		if err != nil {
			if o.Check() != nil || errors.Is(err, context.Canceled) {
				return nil, nil, err
			}
			return func() { a.smbConnectFailed(index, c, requested, true, err) }, nil, nil
		}
		return func() {
			if len(names) == 0 {
				a.smbConnectFailed(index, c, requested, true, errors.New("No visible disk shares."))
				return
			}
			a.choose("SMB shares", names, func(i int) {
				c.Share = names[i]
				a.requestedRestore, a.restoreNextConnection = requested, true
				a.connectRemote(index, c)
			})
		}, nil, nil
	})
	if a.task != nil {
		a.task.cancelStatus = "Connection cancelled"
	}
}

func (a *App) smbConnectFailed(index int, c remotefs.Config, requested *recentConnection, restore bool, err error) {
	a.Status = err.Error()
	message := c.Label() + "\n" + err.Error()
	if c.Share == "" {
		message += "\nYou can enter smb://server/share directly."
	}
	a.confirm("Connection failed", message, []string{"Edit", "Retry", "Cancel"}, func(i int) {
		switch i {
		case 0:
			a.smbConnectionForm(index, c, requested, restore, 0)
		case 1:
			a.requestedRestore, a.restoreNextConnection = requested, restore
			a.connectRemote(index, c)
		}
	})
}
