// Command vapidkeys prints a new VAPID key pair for browser Web Push, in the
// form the API reads from .env. Run it on the server and paste the output
// into .env yourself: VAPID_PRIVATE_KEY is a secret and must not be
// committed, shared or logged.
package main

import (
	"fmt"
	"os"

	"catetin-backend/internal/webpush"
)

func main() {
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		fmt.Fprintln(os.Stderr, "generate VAPID keys:", err)
		os.Exit(1)
	}
	fmt.Printf("VAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\nVAPID_SUBJECT=mailto:you@example.com\n", pub, priv)
}
