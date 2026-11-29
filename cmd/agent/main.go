// Command doofer-agent is the PC agent (Windows and Linux): it links the PC
// to an MQTT broker and runs the actions approved on the PC.
//
// Build it (on Windows without a console window), optionally baking in where
// updates come from:
//
//	GOOS=windows go build -trimpath \
//	  -ldflags "-H=windowsgui -s -w -X main.version=1.0.0 \
//	    -X main.updateURL=https://github.com/OWNER/REPO/releases/download/agent-latest" \
//	  -o doofer-agent.exe ./cmd/agent
package main

import (
	"os"

	"github.com/ivankaizer/doofer/internal/agent"
)

var (
	version = "dev"
	// updateURL is the release folder the tray's updates come from.
	updateURL = ""
)

func main() {
	os.Exit(agent.Main(os.Args[1:], agent.NewPlatform(), agent.Options{
		Version:   version,
		UpdateURL: updateURL,
	}))
}
