package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"time"

	chatmodel "spool/internal/model"
)

func decorateDSHAttachment(chatID string, part *chatmodel.Part) {
	if part.Attachment == nil || part.NativeAttachment == nil || part.ID == "" {
		return
	}
	file := *part.Attachment
	file.ID = part.ID
	if file.Name == "" {
		file.Name = "image"
	}
	resource := "/api/chats/" + url.PathEscape(chatID) + "/attachments?id=" + url.QueryEscape(part.ID)
	file.PreviewURL, file.DownloadURL = resource, resource+"&download=1"
	part.Attachment = &file
}

func (a *App) dshAttachmentResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session) {
	id := r.URL.Query().Get("id")
	if id == "" || len(id) > 2048 || chat.NativeSessionID == "" {
		apiError(w, http.StatusNotFound, "Attachment not found")
		return
	}
	if err := a.store.checkDSHBinding(chat); err != nil {
		apiError(w, http.StatusServiceUnavailable, "DSH attachment source is unavailable")
		return
	}
	if !a.store.agentEnabled(chat.Backend) {
		apiError(w, http.StatusServiceUnavailable, "DSH attachment source is unavailable")
		return
	}
	host, ok := a.store.dshRunner().(interface {
		DSHAttachment(context.Context, string, string, string) (chatmodel.Part, []byte, error)
	})
	directory, err := a.store.sessionDirectory(chat)
	if !ok || err != nil {
		apiError(w, http.StatusServiceUnavailable, "DSH attachment source is unavailable")
		return
	}
	// Runner 在同一 Host generation 的完整原生日志中核对 part 归属。
	part, data, err := host.DSHAttachment(r.Context(), chat.NativeSessionID, id, directory)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			apiError(w, http.StatusNotFound, "Attachment not found")
		} else {
			apiError(w, http.StatusServiceUnavailable, "DSH attachment is unavailable")
		}
		return
	}
	if part.ID != id || part.Attachment == nil || part.NativeAttachment == nil || len(data) > maxUploadBytes {
		apiError(w, http.StatusServiceUnavailable, "DSH attachment is unavailable")
		return
	}
	name := part.Attachment.Name
	if name == "" {
		name = "image"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if part.Kind == "image" && r.URL.Query().Get("download") != "1" {
		detected := http.DetectContentType(data)
		if !safeProjectImage(detected) {
			apiError(w, 400, errImagePreview.Error())
			return
		}
		serveImageContent(w, r, name, detected, time.Time{}, bytes.NewReader(data))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
