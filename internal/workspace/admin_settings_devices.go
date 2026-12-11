package workspace

import (
	"context"
	"errors"
	"strings"
	"time"

	"spool/relay"
)

type adminRelayDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
	RequestID string `json:"request_id,omitempty"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
}

type adminRelayDevices struct {
	Devices []adminRelayDevice `json:"devices"`
	Pending []adminRelayDevice `json:"pending"`
}

type adminRelayPairing struct {
	UserID    string
	Code      string
	ExpiresAt int64
}

func (s *Service) clearAdminPairingsLocked() {
	if s.relayDevices != nil {
		for invitation := range s.adminPairings {
			s.relayDevices.CancelInvitation(invitation)
		}
	}
	s.adminPairings = nil
}

func (s *Service) adminRelayDevices() (adminRelayDevices, error) {
	if !s.mu.TryLock() {
		return adminRelayDevices{}, errors.New("Host is busy; retry device status")
	}
	defer s.mu.Unlock()
	d, err := s.relayDevicesLocked()
	if err != nil {
		return adminRelayDevices{}, errors.New("Could not read paired Relay devices")
	}
	snapshot := d.Snapshot()
	result := adminRelayDevices{Devices: []adminRelayDevice{}, Pending: []adminRelayDevice{}}
	for _, device := range snapshot.Devices {
		result.Devices = append(result.Devices, adminRelayDevice{ID: device.ID, Name: device.Name, CreatedAt: device.CreatedAt})
	}
	for _, request := range snapshot.Pending {
		result.Pending = append(result.Pending, adminRelayDevice{ID: request.ID, Name: request.Name, CreatedAt: request.CreatedAt, RequestID: request.RequestID, ExpiresAt: request.ExpiresAt})
	}
	return result, nil
}

func (s *Service) createAdminRelayPairing(ctx context.Context, userID string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkAdminExecution(ctx); err != nil {
		return nil, err
	}
	code, err := s.relayPairingCodeLocked()
	if err != nil {
		return nil, err
	}
	p, err := relay.ParsePairing(code)
	if err != nil {
		return nil, err
	}
	parts := []string{}
	fingerprint := relay.DeviceFingerprint(p.PublicKey)
	for i := 0; i < len(fingerprint); i += 8 {
		parts = append(parts, fingerprint[i:i+8])
	}
	// The host permits only one current invitation. Do not persist its embedded
	// admission credential in durable operation history.
	s.adminPairings = map[string]adminRelayPairing{p.Invitation: {UserID: userID, Code: code, ExpiresAt: p.ExpiresAt}}
	return map[string]any{"invitation_id": p.Invitation, "expires_at": p.ExpiresAt, "relay_url": p.RelayURL, "server_id": p.ID(), "fingerprint": strings.Join(parts, " "), "device_approval_required": true, "code_capability": "admin.settings.relay.pairing.get"}, nil
}

func (s *Service) getAdminRelayPairing(userID, invitation string) (any, error) {
	if !s.mu.TryLock() {
		return nil, errors.New("Host is busy; retry pairing status")
	}
	defer s.mu.Unlock()
	p, ok := s.adminPairings[invitation]
	if ok && p.ExpiresAt <= time.Now().Unix() {
		delete(s.adminPairings, invitation)
	}
	if !ok || s.relay == nil || p.UserID != userID || p.ExpiresAt <= time.Now().Unix() {
		return nil, errors.New("Pairing invitation is no longer available; create a new invitation")
	}
	return map[string]any{"code": p.Code, "expires_at": p.ExpiresAt}, nil
}

func (s *Service) adminADBStatus() (any, error) {
	if !s.mu.TryLock() {
		return nil, errors.New("Host is busy; retry ADB status")
	}
	defer s.mu.Unlock()
	settings, err := s.Store.Settings()
	if err != nil {
		return nil, err
	}
	status := s.adbBridgeStatusLocked()
	installed := s.adb != nil && s.adb.Available()
	state := "ready"
	switch {
	case !settings.ADBBridgeEnabled:
		state = "disabled"
	case !installed:
		state = "adb_missing"
	case s.server == nil:
		state = "service_stopped"
	case len(status.Devices) > 0:
		state = "devices_attached"
	}
	devices := []map[string]string{}
	for _, device := range status.Devices {
		devices = append(devices, map[string]string{"owner_id": device.Owner, "transport": string(device.Transport), "serial": device.Serial})
	}
	return map[string]any{"enabled": settings.ADBBridgeEnabled, "installed": installed, "state": state, "available": state == "ready" || state == "devices_attached", "devices": devices, "member_grants_required": true}, nil
}
