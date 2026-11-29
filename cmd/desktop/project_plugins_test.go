package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestProjectPluginWindowBindingAndRoutes(t *testing.T) {
	request := projectPluginRequest{ID: "wiki", Project: "project-123", Account: "account-123"}
	mount := "/web/" + strings.Repeat("a", 52) + "/"
	for _, address := range []string{"http://127.0.0.1:8787/", "https://relay.example" + mount} {
		page := projectPluginPageURL(address, request)
		u, err := url.Parse(page)
		if err != nil || u.Query().Get("project") != request.Project || u.Query().Get("account") != request.Account || !strings.HasSuffix(u.Path, "/wiki.html") || strings.Contains(address, mount) && !strings.HasPrefix(u.Path, mount) {
			t.Fatalf("binding lost: %s %v", page, err)
		}
		target := strings.TrimSuffix(address, "/") + desktopProjectPluginPath + "?" + url.Values{"plugin": {"wiki"}, "project": {request.Project}, "account": {request.Account}}.Encode()
		// Reserved native paths live at the origin even for mounted relay pages.
		origin, _ := url.Parse(address)
		origin.Path = desktopProjectPluginPath
		origin.RawQuery = strings.SplitN(target, "?", 2)[1]
		if got, ok := projectPluginNavigation(address, origin.String()); !ok || got != request {
			t.Fatalf("valid request: %+v %v", got, ok)
		}
	}
	for _, target := range []string{
		"https://evil.example/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=evil&project=project-123&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=../private&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123&account=other",
	} {
		if _, ok := projectPluginNavigation("http://127.0.0.1:8787/", target); ok {
			t.Errorf("invalid request accepted: %s", target)
		}
	}
	if got := projectPluginPageURL("http://127.0.0.1:8787/", projectPluginRequest{ID: "unknown", Project: request.Project, Account: request.Account}); got != "" {
		t.Fatal("unregistered page", got)
	}
}
