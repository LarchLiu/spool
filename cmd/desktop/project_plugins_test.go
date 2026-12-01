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
		origin.RawQuery += "&conversation=wiki-chat-123"
		want := request
		want.Conversation = "wiki-chat-123"
		got, ok := projectPluginNavigation(address, origin.String())
		if !ok || got != want {
			t.Fatalf("valid notification request: %+v %v", got, ok)
		}
		targetPage, err := url.Parse(projectPluginPageURL(address, got))
		if err != nil || targetPage.Query().Get("conversation") != want.Conversation {
			t.Fatalf("notification did not reach the reader: %v %v", targetPage, err)
		}
	}
	for _, target := range []string{
		"https://evil.example/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=evil&project=project-123&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=../private&account=account-123",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123&account=other",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123&conversation=../private",
		"http://127.0.0.1:8787/__desktop/project-plugin?plugin=wiki&project=project-123&account=account-123&conversation=wiki-chat-123&conversation=wiki-chat-456",
	} {
		if _, ok := projectPluginNavigation("http://127.0.0.1:8787/", target); ok {
			t.Errorf("invalid request accepted: %s", target)
		}
	}
	if got := projectPluginPageURL("http://127.0.0.1:8787/", projectPluginRequest{ID: "unknown", Project: request.Project, Account: request.Account}); got != "" {
		t.Fatal("unregistered page", got)
	}
}

func TestProjectPluginPageBindingAllowsReaderDocumentNavigation(t *testing.T) {
	for _, root := range []string{"http://127.0.0.1:8787/", "https://relay.example/web/" + strings.Repeat("a", 52) + "/"} {
		address := projectPluginPageURL(root, projectPluginRequest{ID: "wiki", Project: "project-123", Account: "account-123"}) + "&server=Development"
		for _, target := range []string{address, address + "&doc=domains%2Faccess.md#roles"} {
			if !projectPluginPageBound(address, target) {
				t.Errorf("reader navigation lost its host binding: %s", target)
			}
		}
		for _, target := range []string{
			strings.Replace(address, "project-123", "project-456", 1),
			strings.Replace(address, "account-123", "account-456", 1),
			strings.Replace(address, "wiki.html", "index.html", 1),
			address + "&account=account-456",
			address + "&doc=index.md&doc=other.md",
			address + "&unknown=value",
			"https://evil.example/wiki.html?project=project-123&account=account-123&server=Development",
		} {
			if projectPluginPageBound(address, target) {
				t.Errorf("changed host binding accepted: %s", target)
			}
		}
	}
}

func TestProjectPluginTaskNavigationReturnsToDesktopWorkspace(t *testing.T) {
	request := projectPluginRequest{ID: "kanban", Project: "project-123", Account: "account-123"}
	mount := "/web/" + strings.Repeat("a", 52) + "/"
	for _, address := range []string{
		"http://127.0.0.1:8787", // LocalWebURL has no trailing slash in packaged builds.
		"http://127.0.0.1:8787/",
		"http://[::1]:8787",
		"https://relay.example" + mount,
	} {
		t.Run(address, func(t *testing.T) {
			for _, task := range []string{"", "task-123"} {
				target, err := url.Parse(address)
				if err != nil {
					t.Fatal(err)
				}
				if target.Path == "" {
					target.Path = "/"
				}
				query := url.Values{"view": {"tasks"}, "project": {request.Project}}
				if task != "" {
					query.Set("task", task)
				}
				target.RawQuery = query.Encode()
				got, ok := projectPluginTaskNavigation(address, target.String(), request)
				want := notificationTarget{URL: target.RequestURI(), User: request.Account}
				if !ok || got != want {
					t.Fatalf("task link fell through to the browser: got %+v, %v; want %+v", got, ok, want)
				}
			}
		})
	}
}

func TestProjectPluginTaskNavigationKeepsServerProjectAndPluginBinding(t *testing.T) {
	request := projectPluginRequest{ID: "kanban", Project: "project-123", Account: "account-123"}
	mount := "/web/" + strings.Repeat("a", 52) + "/"
	address := "https://relay.example" + mount
	for _, target := range []string{
		"https://other.example" + mount + "?view=tasks&project=project-123",
		"https://relay.example/?view=tasks&project=project-123",
		"https://relay.example/web/" + strings.Repeat("b", 52) + "/?view=tasks&project=project-123",
		address + "kanban.html?view=tasks&project=project-123",
		address + "?view=tasks&project=other-project",
		address + "?view=chats&project=project-123",
		address + "?view=tasks&project=project-123&task=../private",
	} {
		if got, ok := projectPluginTaskNavigation(address, target, request); ok {
			t.Errorf("unrelated link routed to the desktop task workspace: %s (%+v)", target, got)
		}
	}
	request.ID = "wiki"
	if _, ok := projectPluginTaskNavigation(address, address+"?view=tasks&project=project-123", request); ok {
		t.Fatal("Wiki link routed through the Kanban task action")
	}
}
