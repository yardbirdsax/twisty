package main

import (
	"fmt"
	"os"

	"github.com/yardbirdsax/twisty/internal/cli"
)

// builtInGoogleClientID and builtInGoogleClientSecret are reserved for a future
// OAuth flow. They are currently unused. Set at build time via -ldflags if needed.
var (
	builtInGoogleClientID     = ""
	builtInGoogleClientSecret = ""
)

// builtInGoogleAPIKey is the Routes API key injected at build time via:
// -ldflags "-X main.builtInGoogleAPIKey=<key>"
var builtInGoogleAPIKey = ""

func main() {
	if err := cli.NewRootCmd(builtInGoogleAPIKey).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
