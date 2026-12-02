package workspace

import (
	"net/http"
	"net/url"
	"strconv"

	chatmodel "spool/internal/model"
)

// Native image results carry their pixels in the transcript. Serve them
// on demand through the same chat authorization as tool details, even after the
// original file has been removed. Live and history responses carry only URLs.
func (a *App) toolImageResponse(w http.ResponseWriter, r *http.Request, chat chatmodel.Session) {
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil || index < 0 {
		apiError(w, 400, "Invalid tool image index")
		return
	}
	historyUnavailable := chat.History != nil && chat.History.Error != ""
	ref := r.URL.Query().Get("ref")
	for _, turn := range chat.Turns {
		for i := max(0, turn.PartStart); i < min(turn.PartEnd, len(chat.Transcript.Parts)); i++ {
			part := chat.Transcript.Parts[i]
			if !toolPart(part) || toolPartRef(chat.ID, turn, i, part) != ref {
				continue
			}
			// A resolved live item does not depend on earlier history being readable.
			liveView := !turn.NativeHistory && nativeImageView(turn, part)
			if historyUnavailable && !liveView {
				continue
			}
			images := part.Images
			paths := viewedImagePaths(part.Name, part.Text)
			if len(images) == 0 && part.Kind == "tool_use" && index < len(paths) && (liveView || turn.NativeHistory) {
				if !liveView && chat.NativeSessionPath == "" {
					apiError(w, 503, "Native session history is unavailable")
					return
				}
				if chat.NativeSessionPath != "" {
					file, readErr := a.store.openNativeTranscript(r.Context(), chat, true)
					if readErr == nil {
						images, readErr = file.ReadCodexToolImages(r.Context(), nativePartTurnID(turn, part), part.ID)
						_ = file.Close()
					}
					if readErr != nil && !liveView {
						apiError(w, 503, "Native session history is unavailable")
						return
					}
				}
				if len(images) == 0 {
					fileRequest := r.Clone(r.Context())
					fileRequest.URL.RawQuery = url.Values{"path": {paths[index]}, "image": {"1"}}.Encode()
					a.sessionFilesResponse(w, fileRequest, chat, "file")
					return
				}
			}
			if index < len(images) {
				serveInlineImage(w, r, "image-"+strconv.Itoa(index+1), images[index])
			} else {
				apiError(w, 404, "Tool image is no longer available")
			}
			return
		}
	}
	if historyUnavailable {
		apiError(w, 503, "Native session history is unavailable")
		return
	}
	apiError(w, 404, "Tool image is no longer available")
}
