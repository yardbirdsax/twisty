package main

import (
	"fmt"
	"os"

	"github.com/yardbirdsax/twisty/internal/cli"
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
