package main

import (
	"fmt"
	"os"
	"runtime/debug"

	"github.com/codenote-net/gh-gemba/cmd"
)

func main() {
	if err := cmd.NewRootCommand(version()).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
