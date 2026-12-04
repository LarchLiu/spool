package websecurity

import "net/http"

// SetMicrophonePolicy prevents microphone delegation in engines that support
// these response headers. WebKitGTK does not consistently enforce the headers:
// embedded previews must also explicitly deny microphone in their allow policy.
func SetMicrophonePolicy(header http.Header) {
	header.Set("Permissions-Policy", "microphone=(self)")
	// WebKitGTK versions using the earlier policy syntax need this as well.
	header.Set("Feature-Policy", "microphone 'self'")
}
