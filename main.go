package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/codenote-net/gh-gemba/cmd"
)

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
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
