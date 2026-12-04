package adbbridge

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/skip2/go-qrcode"
)

// PairingQRCode uses Android Settings' ADB QR format. Its scanner advertises
// the service name in S and uses P for the pairing exchange, including through
// a relay when adb and the phone are on different networks.
func PairingQRCode(service, password string) (string, error) {
	if service == "" || len(service) > 63 || strings.ContainsAny(service, `\;:,`) || password == "" || strings.ContainsAny(password, `\;:,`) {
		return "", fmt.Errorf("invalid ADB QR invitation")
	}
	png, err := qrcode.Encode("WIFI:T:ADB;S:"+service+";P:"+password+";;", qrcode.Medium, 384)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}
