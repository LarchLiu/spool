package relay

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// AdminHandler is served on a separate operator listener, never on the public
// relay handler. The CLI defaults to loopback; remote operators use SSH.
func (s *Server) AdminHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		if !validAdminOrigin(r) || r.URL.RawQuery != "" || r.URL.ForceQuery {
			adminError(w, "invalid administrative request", http.StatusBadRequest)
			return
		}
		if serveAdminAsset(w, r) {
			return
		}
		if !authorized(r, s.opts.AdminToken) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			adminError(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		response := &adminResponse{ResponseWriter: w, status: http.StatusOK}
		w = response
		if r.URL.Path == "/v1/registrations/search" || r.URL.Path == "/v1/activity/search" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.URL.Path == "/v1/activity/search" {
				var input struct {
					Page     int `json:"page"`
					PageSize int `json:"page_size"`
				}
				if !decodeAdminJSON(w, r, &input) {
					return
				}
				if input.Page < 1 || input.PageSize < 1 || input.PageSize > 100 {
					adminError(w, "invalid activity page", http.StatusBadRequest)
					return
				}
				adminJSON(w, http.StatusOK, s.activityPage(input.Page, input.PageSize))
				return
			}
			var input registrationSearch
			if !decodeAdminJSON(w, r, &input) {
				return
			}
			result, err := s.searchRegistrations(input)
			if err != nil {
				adminError(w, err.Error(), http.StatusBadRequest)
				return
			}
			adminJSON(w, http.StatusOK, result)
			return
		}
		if r.URL.Path == "/v1/traffic/search" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var input struct {
				Date string `json:"date"`
			}
			if !decodeAdminJSON(w, r, &input) {
				return
			}
			date, err := time.Parse(time.DateOnly, input.Date)
			if err != nil || date.Format(time.DateOnly) != input.Date {
				adminError(w, "invalid traffic date", http.StatusBadRequest)
				return
			}
			rows, err := s.trafficRows(input.Date)
			if err != nil {
				log.Printf("relay traffic: %v", err)
				adminError(w, "traffic storage unavailable", http.StatusInternalServerError)
				return
			}
			adminJSON(w, http.StatusOK, map[string]any{"rows": rows})
			return
		}
		if r.URL.Path == "/v1/bandwidth" {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			adminJSON(w, http.StatusOK, s.bandwidthStatus())
			return
		}
		if r.URL.Path == "/v1/settings" {
			switch r.Method {
			case http.MethodGet:
				adminJSON(w, http.StatusOK, s.settingsStatus())
			case http.MethodPut:
				var input settingsInput
				if !decodeAdminJSON(w, r, &input) {
					return
				}
				if err := s.updateSettings(input); err != nil {
					if errors.Is(err, errInvalidSettings) || errors.Is(err, errInvalidEgressServer) || errors.Is(err, errInvalidBandwidth) || errors.Is(err, errSettingsTooLarge) {
						adminError(w, err.Error(), http.StatusBadRequest)
					} else {
						log.Printf("relay settings operation failed: %v", err)
						adminError(w, "settings storage unavailable", http.StatusInternalServerError)
					}
					return
				}
				adminJSON(w, http.StatusOK, s.settingsStatus())
			default:
				w.Header().Set("Allow", "GET, PUT")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		if r.URL.Path == "/v1/proxy-detection" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if s.settingsStatus().PublicURL == "" {
				adminError(w, "请先设置 Relay 公网地址。", http.StatusBadRequest)
				return
			}
			s.StartProxyDetection()
			adminJSON(w, http.StatusAccepted, s.settingsStatus())
			return
		}
		if r.URL.Path == "/v1/registrations" {
			switch r.Method {
			case http.MethodGet:
				adminJSON(w, http.StatusOK, map[string]any{"registrations": s.registrationStatuses("")})
			case http.MethodPost:
				var input struct {
					Name string `json:"name"`
				}
				if !decodeAdminJSON(w, r, &input) {
					return
				}
				defer s.auditFailure(response, "generate", nil)
				registration, token, err := s.CreateRegistration(input.Name)
				if err != nil {
					registrationError(w, err)
					return
				}
				w.Header().Set("Location", "/v1/registrations/"+registration.ID)
				adminJSON(w, http.StatusCreated, issuedRegistration{registration, token})
			default:
				w.Header().Set("Allow", "GET, POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		if r.URL.Path == "/v1/registrations/batch" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var input struct {
				Count int `json:"count"`
			}
			if !decodeAdminJSON(w, r, &input) {
				return
			}
			if input.Count < 1 || input.Count > maxRegistrationBatch {
				registrationError(w, ErrInvalidRegistrationCount)
				return
			}
			defer s.auditFailure(response, "generate", nil)
			issued, err := s.createRegistrations(make([]string, input.Count))
			if err != nil {
				registrationError(w, err)
				return
			}
			adminJSON(w, http.StatusCreated, map[string]any{"registrations": issued})
			return
		}
		if r.URL.Path == "/v1/registrations/purge" {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				adminError(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var input struct {
				IDs []string `json:"ids"`
			}
			if !decodeAdminJSON(w, r, &input) {
				return
			}
			// The request body limit holds about this many IDs.
			if len(input.IDs) == 0 || len(input.IDs) > 256 || slices.ContainsFunc(input.IDs, func(id string) bool { return !validToken(id) }) {
				adminError(w, "ids must list 1–256 registration IDs", http.StatusBadRequest)
				return
			}
			defer s.auditFailure(response, "purge", input.IDs)
			purged, err := s.PurgeRegistrations(input.IDs)
			if err != nil {
				registrationError(w, err)
				return
			}
			adminJSON(w, http.StatusOK, map[string]int{"purged": purged})
			return
		}
		id, ok := strings.CutPrefix(r.URL.Path, "/v1/registrations/")
		if !ok || !validToken(id) {
			adminError(w, "not found", http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			list := s.registrationStatuses(id)
			if len(list) == 0 {
				registrationError(w, ErrRegistrationNotFound)
				return
			}
			adminJSON(w, http.StatusOK, list[0])
		case http.MethodPatch:
			var input struct {
				WebBlocked *bool `json:"web_blocked"`
			}
			if !decodeAdminJSON(w, r, &input) {
				return
			}
			if input.WebBlocked == nil {
				adminError(w, "web_blocked is required", 400)
				return
			}
			action := "allow"
			if *input.WebBlocked {
				action = "disable"
			}
			defer s.auditFailure(response, action, []string{id})
			if err := s.setWebBlocked(id, *input.WebBlocked); err != nil {
				registrationError(w, err)
				return
			}
			list := s.registrationStatuses(id)
			if len(list) == 0 {
				registrationError(w, ErrRegistrationNotFound)
				return
			}
			adminJSON(w, 200, list[0])
		case http.MethodDelete:
			defer s.auditFailure(response, "revoke", []string{id})
			if err := s.RevokeRegistration(id); err != nil {
				registrationError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PATCH, DELETE")
			adminError(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

func validAdminOrigin(r *http.Request) bool {
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true // CLI callers use explicit bearer authorization as before.
	}
	if len(origins) != 1 {
		return false
	}
	u, err := url.Parse(origins[0])
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	// HTTPS may terminate at the operator's reverse proxy. No cookies grant
	// access, and forwarded headers never determine administrative authority.
	return u.Scheme == "https" || (u.Scheme == "http" && r.TLS == nil)
}

func decodeAdminJSON(w http.ResponseWriter, r *http.Request, input any) bool {
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		adminError(w, "application/json is required", http.StatusUnsupportedMediaType)
		return false
	}
	limit := int64(16384)
	if r.URL.Path == "/v1/settings" {
		// A complete policy can contain 1000 Server ID overrides.
		limit = maxRelaySettingsBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(input) != nil || decoder.Decode(new(any)) != io.EOF {
		adminError(w, "invalid administrative JSON", http.StatusBadRequest)
		return false
	}
	return true
}

func registrationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidRegistration), errors.Is(err, ErrInvalidRegistrationCount):
		adminError(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrRegistrationExists):
		adminError(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrRegistrationNotFound):
		adminError(w, err.Error(), http.StatusNotFound)
	default:
		log.Printf("relay registration operation failed: %v", err)
		adminError(w, "registration storage unavailable", http.StatusInternalServerError)
	}
}

func adminError(w http.ResponseWriter, message string, status int) {
	adminJSON(w, status, map[string]string{"error": message})
}
func adminJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
