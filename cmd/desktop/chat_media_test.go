package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDesktopChatMicrophonePolicy(t *testing.T) {
	vite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A development asset response must not remove the desktop's policy.
		w.Header().Set("Permissions-Policy", "microphone=*")
		_, _ = io.WriteString(w, "<!doctype html><title>Chat</title>")
	}))
	t.Cleanup(vite.Close)
	dev := newTestDevFrontend(t, vite.URL, nil)
	profiles, err := defaultDesktopServers().save(desktopServer{Name: "Voice fixture", Address: vite.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	server := profiles.Entries[len(profiles.Entries)-1]
	packaged := newTestServerGateway(t, profiles)
	development, err := startDesktopServerGateway(dev, profiles)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(development.close)
	for _, address := range []string{dev.url, packaged.url + desktopServerMount(server), development.url + desktopServerMount(server)} {
		response, err := http.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("chat assets %s: HTTP %d", address, response.StatusCode)
		}
		for _, policy := range response.Header.Values("Permissions-Policy") {
			if policy != "microphone=(self)" {
				t.Errorf("chat assets %s permit microphone delegation: %q", address, policy)
			}
		}
		if response.Header.Get("Permissions-Policy") == "" || response.Header.Get("Feature-Policy") != "microphone 'self'" {
			t.Errorf("chat assets %s lack the microphone policy", address)
		}
	}
}
