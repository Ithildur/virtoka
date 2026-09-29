// Command releasever exposes the release build's strict SemVer rules to shell tooling.
package main

import (
	"fmt"
	"os"

	"github.com/Ithildur/virtoka/internal/version"
)

func main() {
	if len(os.Args) != 3 || (os.Args[1] != "validate" && os.Args[1] != "channel") {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/releasever validate VERSION | channel VERSION")
		os.Exit(2)
	}
	channel, err := version.ChannelFor(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if os.Args[1] == "channel" {
		fmt.Println(channel)
	}
}
