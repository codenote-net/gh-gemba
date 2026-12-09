package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/codenote-net/gh-gemba/cmd"
)

// releaseVersion is set by the release workflow.
var releaseVersion string

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := cmd.NewRootCommand(version()).ExecuteContext(ctx)
	stop()
	if code := cmd.ExitCode(err); code != 0 {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(code)
	}
}

func version() string {
	if releaseVersion != "" {
		return releaseVersion
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
