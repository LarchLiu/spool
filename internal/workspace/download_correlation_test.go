package workspace

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDesktopDownloadCorrelationDoesNotChangeFileResponse(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "report.bin")
	if err := os.WriteFile(path, []byte("streamed file"), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "/api/chats/chat/file?path=report.bin&download=1&__desktop_download=AAAAAAAAAAAAAAAAAAAAAAAAAA_00000000-0000-0000-0000-000000000001", nil)
	response := httptest.NewRecorder()
	(&App{}).serveOpenFile(response, request, file, info, "report.bin", false)
	if response.Code != 200 || response.Body.String() != "streamed file" || !strings.HasPrefix(response.Header().Get("Content-Disposition"), "attachment;") || response.Header().Get("Content-Length") != "13" {
		t.Fatalf("download correlation changed the existing file contract: %d %v %q", response.Code, response.Header(), response.Body.String())
	}
}
