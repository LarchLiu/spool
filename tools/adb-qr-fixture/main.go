// An inert QR fixture for the production Desktop/Web dialog's browser checks.
package main

import (
	"encoding/json"
	"log"
	"os"

	"spool/internal/adbbridge"
)

func main() {
	qr, err := adbbridge.PairingQRCode("spool-synthetic", "012345678901")
	if err != nil {
		log.Fatal(err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(map[string]string{"qr": qr}); err != nil {
		log.Fatal(err)
	}
}
