package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"spool/internal/workspace"
)

func findUser(s *workspace.Store, ref string) (workspace.User, error) {
	users, err := s.Users()
	if err != nil {
		return workspace.User{}, err
	}
	for _, u := range users {
		if u.ID == ref {
			return u, nil
		}
	}
	for _, u := range users {
		if strings.EqualFold(u.Username, ref) {
			return u, nil
		}
	}
	return workspace.User{}, fmt.Errorf("unknown user %q (use 'user list')", ref)
}

func userInput(u workspace.User) workspace.UserInput {
	return workspace.UserInput{ID: u.ID, Username: u.Username, Nickname: u.Nickname, Disabled: u.Disabled, RemoteDesktop: u.RemoteDesktop, ADBBridge: u.ADBBridge}
}

func addUsers(root *command, out io.Writer) {
	c := root.add("user", "List, create and update user accounts", "Run while the service is stopped. Password changes read SPOOL_NEW_PASSWORD (12-72 bytes).\nUpdating an account revokes its existing login sessions. Disabled accounts retain history.\nFederated accounts are listed with source_server_id and cannot use local credentials.")
	list := c.add("list", "List accounts including disabled users", "")
	list.run = func(_ context.Context, s *workspace.Service) error {
		v, err := s.Store.Users()
		if err != nil {
			return err
		}
		return writeJSON(out, v)
	}
	add := c.add("add", "Create a login account", "Set SPOOL_NEW_PASSWORD in the environment; passwords are never accepted as command arguments.\nExample: SPOOL_NEW_PASSWORD='a-long-unique-password' spool-server user add --username alice")
	username := add.flags.String("username", "", "Unique login name (required)")
	nickname := add.flags.String("nickname", "", "Display name; defaults to username")
	remoteDesktop := add.flags.Bool("remote-desktop", false, "Grant access to the host desktop when remote desktop is enabled")
	adbBridge := add.flags.Bool("adb-bridge", false, "Allow sharing Android devices with this host's adb when the ADB bridge is enabled")
	admin := add.flags.Bool("admin", false, "Administrator role; defaults to true for the first local account (--admin=true/false)")
	add.validate = func() error {
		if err := required("username", *username); err != nil {
			return err
		}
		_, err := envRequired("SPOOL_NEW_PASSWORD")
		return err
	}
	add.run = func(_ context.Context, s *workspace.Service) error {
		name := *nickname
		if name == "" {
			name = *username
		}
		password, _ := envRequired("SPOOL_NEW_PASSWORD")
		input := workspace.UserInput{Username: *username, Nickname: name, Password: password, RemoteDesktop: *remoteDesktop, ADBBridge: *adbBridge}
		if changed(add, "admin") {
			input.Admin = admin
		}
		v, err := s.Store.SaveUser(input)
		if err != nil {
			return err
		}
		return writeJSON(out, v)
	}
	update := c.add("update", "Change account details, administrator role, password, remote desktop or ADB bridge access", "Only supplied fields change. Use --password to read the new password from SPOOL_NEW_PASSWORD.\nRemote desktop grants allow control of the host's full desktop, independently of project permissions.\nADB bridge grants let the user add Android devices to this host's adb, where every agent can use them.")
	ref := update.flags.String("user", "", "Current username or ID (required)")
	newName := update.flags.String("username", "", "New login name")
	newNick := update.flags.String("nickname", "", "New display name")
	password := update.flags.Bool("password", false, "Reset password from SPOOL_NEW_PASSWORD")
	newRemoteDesktop := update.flags.Bool("remote-desktop", false, "Grant or revoke host desktop access (--remote-desktop=true/false)")
	newADBBridge := update.flags.Bool("adb-bridge", false, "Grant or revoke sharing Android devices with this host's adb (--adb-bridge=true/false)")
	newAdmin := update.flags.Bool("admin", false, "Grant or revoke the administrator role for a local account (--admin=true/false)")
	update.validate = func() error {
		if err := required("user", *ref); err != nil {
			return err
		}
		if !changed(update, "username") && !changed(update, "nickname") && !*password && !changed(update, "remote-desktop") && !changed(update, "adb-bridge") && !changed(update, "admin") {
			return usage("supply --username, --nickname, --password, --admin, --remote-desktop or --adb-bridge")
		}
		if *password {
			_, err := envRequired("SPOOL_NEW_PASSWORD")
			return err
		}
		return nil
	}
	update.run = func(_ context.Context, s *workspace.Service) error {
		u, err := findUser(s.Store, *ref)
		if err != nil {
			return err
		}
		if u.SourceServerID != "" && (changed(update, "username") || changed(update, "nickname") || *password) {
			return fmt.Errorf("federated usernames, display names and passwords cannot be edited locally")
		}
		v := userInput(u)
		if changed(update, "admin") {
			v.Admin = newAdmin
		}
		if changed(update, "username") {
			v.Username = *newName
		}
		if changed(update, "nickname") {
			v.Nickname = *newNick
		}
		if *password {
			v.Password, _ = envRequired("SPOOL_NEW_PASSWORD")
		}
		if changed(update, "remote-desktop") {
			v.RemoteDesktop = *newRemoteDesktop
		}
		if changed(update, "adb-bridge") {
			v.ADBBridge = *newADBBridge
		}
		saved, err := s.Store.SaveUser(v)
		if err != nil {
			return err
		}
		return writeJSON(out, saved)
	}
	for _, action := range []string{"enable", "disable"} {
		n := c.add(action, strings.Title(action)+" a login account", "Retains projects and chat history; existing login sessions are revoked.")
		ref := n.flags.String("user", "", "Username or ID (required)")
		n.validate = func() error { return required("user", *ref) }
		n.run = func(_ context.Context, s *workspace.Service) error {
			u, err := findUser(s.Store, *ref)
			if err != nil {
				return err
			}
			v := userInput(u)
			v.Disabled = action == "disable"
			saved, err := s.Store.SaveUser(v)
			if err != nil {
				return err
			}
			return writeJSON(out, saved)
		}
	}
}
