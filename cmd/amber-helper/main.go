package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/danielgtaylor/huma/v2"

	"github.com/appleton/camber/pkg/camber-helper/logging"
	"github.com/appleton/camber/pkg/camber-helper/native"
	"github.com/appleton/camber/pkg/common/version"
)

func main() {
	// The internal provider transport owns stdout. Never start an LSP
	// server or write command usage into its conversation stream.
	if len(os.Args) == 4 && os.Args[1] == "native-provider" {
		if err := native.Serve(os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	huma.DefaultArrayNullable = false

	logging.Init()
	rootCmd := rootCommand()

	slog.Info("amber-helper", slog.String("version", version.Human()), "pid", os.Getpid())

	if cmd, err := rootCmd.ExecuteC(); err != nil {
		if cmd.Name() == "serve" || cmd.Name() == "daemon" || (cmd.Parent() != nil && cmd.Parent().Name() == "daemon") {
			os.Exit(1)
		}
		fmt.Println(err)
	}
}
