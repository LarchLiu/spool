package workspace

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"

	"spool/internal/adbbridge"
	chatmodel "spool/internal/model"
)

// 邀请仅在内存中保存，只向发起登录所属账号显示。二维码密码由服务端在配对时读取。
type adbPairing struct {
	ID          string `json:"id"`
	Device      string `json:"device"`
	Service     string `json:"service"`
	QR          string `json:"qr"`
	RemainingMS int64  `json:"remaining_ms"`

	password, session    string
	userEpoch, hostEpoch uint64
	sequence             uint64
	expiresAt            time.Time
}

type adbPairingDevice struct{ owner, target string }

const (
	adbPairingLifetime        = 30 * time.Second
	adbPairingPerAccount      = 8
	adbPairingTotal           = 128
	adbPairingHistoryPerOwner = 32
	adbPairingHistoryTotal    = 512
)

func (p adbPairing) display(now time.Time) adbPairing {
	p.RemainingMS = max(1, p.expiresAt.Sub(now).Milliseconds())
	return p
}

func (p *adbPairing) clear() { p.QR, p.password = "", "" }

// 调用方按此顺序持有 adbPairingMu 和 configMu（读锁）。代次检查和邀请表修改
// 因此不会跨越网桥开关；已结束的邀请仅保留短期顺序记录，拒绝迟到的旧创建请求。
func (a *App) pruneADBPairings(owner string, now time.Time) error {
	creators := map[string]authIdentity{}
	for key, pairing := range a.adbPairings {
		if !a.settings.ADBBridgeEnabled || pairing.hostEpoch != a.adbEpoch || !now.Before(pairing.expiresAt.Add(adbPairingLifetime)) {
			delete(a.adbPairings, key)
			continue
		}
		if owner != "" && owner != key.owner {
			continue
		}
		creator, checked := creators[pairing.session]
		if !checked {
			var err error
			creator, err = a.store.authenticateHash(pairing.session)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			creators[pairing.session] = creator
		}
		if creator.User.ID != key.owner || !creator.User.ADBBridge || creator.adbEpoch != pairing.userEpoch {
			delete(a.adbPairings, key)
			continue
		}
		if pairing.QR != "" && !now.Before(pairing.expiresAt) {
			pairing.clear()
			a.adbPairings[key] = pairing
		}
	}
	return nil
}

func (a *App) adbPairingSnapshot(id authIdentity) []adbPairing {
	a.adbPairingMu.Lock()
	defer a.adbPairingMu.Unlock()
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	result := []adbPairing{}
	if !id.User.ADBBridge || !a.settings.ADBBridgeEnabled {
		return result
	}
	current, err := a.store.authenticateHash(id.TokenHash)
	if err != nil || !current.User.ADBBridge || current.User.ID != id.User.ID || current.adbEpoch != id.adbEpoch ||
		a.pruneADBPairings(id.User.ID, time.Now()) != nil {
		return result
	}
	now := time.Now()
	for key, pairing := range a.adbPairings {
		if key.owner == id.User.ID && pairing.QR != "" && now.Before(pairing.expiresAt) {
			result = append(result, pairing.display(now))
		}
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].expiresAt.Before(result[j].expiresAt) || result[i].expiresAt.Equal(result[j].expiresAt) && result[i].ID < result[j].ID
	})
	return result
}

// 手动撤销和扫码消费均按发起登录隔离。扫码时另行验证当前授权、代次和
// 有效期，并在同一临界区移除凭据，确保两个配对流不能消费同一个邀请。
func (a *App) takeADBPairing(id authIdentity, key string, consume bool, hostEpoch uint64) (string, bool) {
	a.adbPairingMu.Lock()
	defer a.adbPairingMu.Unlock()
	if consume {
		a.configMu.RLock()
		defer a.configMu.RUnlock()
	}
	for device, pairing := range a.adbPairings {
		if device.owner != id.User.ID || pairing.ID != key || pairing.session != id.TokenHash || pairing.QR == "" {
			continue
		}
		if consume {
			current, err := a.store.authenticateHash(id.TokenHash)
			if err != nil || !current.User.ADBBridge || current.adbEpoch != id.adbEpoch || pairing.userEpoch != current.adbEpoch ||
				!a.settings.ADBBridgeEnabled || a.adbEpoch != hostEpoch || pairing.hostEpoch != hostEpoch || !time.Now().Before(pairing.expiresAt) {
				return "", false
			}
		}
		password := pairing.password
		pairing.clear()
		a.adbPairings[device] = pairing
		return password, true
	}
	return "", false
}

func (a *App) adbPairingRoute(w http.ResponseWriter, r *http.Request, id authIdentity, suffix string) {
	if suffix == "" && r.Method == http.MethodGet {
		apiJSON(w, http.StatusOK, a.adbPairingSnapshot(id))
		return
	}
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	if suffix != "" {
		if _, ok := a.takeADBPairing(id, strings.TrimPrefix(suffix, "/"), false, 0); !ok {
			http.NotFound(w, r)
			return
		}
		a.store.changes.publish(changeADBBridge)
		apiJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	enabled, epoch := a.adbBridgeAccess()
	if !enabled || !id.User.ADBBridge || !a.adb.Available() {
		apiError(w, http.StatusForbidden, "The ADB bridge is unavailable or not authorized.")
		return
	}
	started := time.Now()
	var input struct {
		Device   string `json:"device"`
		Name     string `json:"name"`
		Sequence uint64 `json:"sequence"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	input.Device = strings.TrimSpace(input.Device)
	if input.Device == "" || len(input.Device) > 96 || len(input.Name) > 96 || input.Sequence == 0 {
		apiError(w, http.StatusBadRequest, "Invalid pairing request")
		return
	}
	if strings.TrimSpace(input.Name) == "" {
		input.Name = input.Device
	}
	secret, err := rand.Int(rand.Reader, big.NewInt(1_000_000_000_000))
	if err != nil {
		apiError(w, 500, "Could not create pairing QR code")
		return
	}
	pairing := adbPairing{ID: chatmodel.NewID(), Device: input.Name, password: fmt.Sprintf("%012d", secret),
		Service: "spool-" + chatmodel.NewID(), session: id.TokenHash, userEpoch: id.adbEpoch, hostEpoch: epoch, sequence: input.Sequence}
	// Android Settings 使用 S 字段作为 mDNS 服务实例名称。
	pairing.QR, err = adbbridge.PairingQRCode(pairing.Service, pairing.password)
	if err != nil {
		apiError(w, 500, "Could not create pairing QR code")
		return
	}
	key := adbPairingDevice{owner: id.User.ID, target: input.Device}
	status := a.publishADBPairing(r, key, &pairing, started)
	if status != http.StatusOK {
		apiError(w, status, http.StatusText(status))
		return
	}
	a.store.changes.publish(changeADBBridge)
	apiJSON(w, http.StatusOK, struct {
		ID          string `json:"id"`
		Service     string `json:"service"`
		RemainingMS int64  `json:"remaining_ms"`
	}{pairing.ID, pairing.Service, pairing.display(time.Now()).RemainingMS})
}

func (a *App) publishADBPairing(r *http.Request, key adbPairingDevice, pairing *adbPairing, started time.Time) int {
	a.adbPairingMu.Lock()
	defer a.adbPairingMu.Unlock()
	a.configMu.RLock()
	defer a.configMu.RUnlock()
	if !a.settings.ADBBridgeEnabled || a.adbEpoch != pairing.hostEpoch {
		return http.StatusForbidden
	}
	if err := a.pruneADBPairings("", time.Now()); err != nil {
		return http.StatusServiceUnavailable
	}
	creator, err := a.store.authenticateHash(pairing.session)
	if err != nil || creator.User.ID != key.owner || !creator.User.ADBBridge || creator.adbEpoch != pairing.userEpoch {
		return http.StatusForbidden
	}
	now := time.Now()
	if r.Context().Err() != nil || now.Sub(started) >= adbPairingLifetime {
		return http.StatusRequestTimeout
	}
	if old, exists := a.adbPairings[key]; exists && old.sequence >= pairing.sequence {
		return http.StatusConflict
	}
	var active, owned, history, ownedHistory int
	for device, old := range a.adbPairings {
		if device == key {
			continue
		}
		history++
		if device.owner == key.owner {
			ownedHistory++
		}
		if old.QR != "" && now.Before(old.expiresAt) {
			active++
			if device.owner == key.owner {
				owned++
			}
		}
	}
	if active >= adbPairingTotal || owned >= adbPairingPerAccount || history >= adbPairingHistoryTotal || ownedHistory >= adbPairingHistoryPerOwner {
		return http.StatusTooManyRequests
	}
	if a.adbPairings == nil {
		a.adbPairings = make(map[adbPairingDevice]adbPairing)
	}
	pairing.expiresAt = now.Add(adbPairingLifetime)
	a.adbPairings[key] = *pairing
	return http.StatusOK
}
