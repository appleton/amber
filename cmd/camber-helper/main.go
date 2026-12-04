package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/danielgtaylor/huma/v2"

	"github.com/appleton/camber/pkg/camber-helper/logging"
	"github.com/appleton/camber/pkg/common/version"
)

func main() {
	huma.DefaultArrayNullable = false

	logging.Init()
	rootCmd := rootCommand()

	slog.Info("camber-helper", slog.String("version", version.Human()), "pid", os.Getpid())

	if cmd, err := rootCmd.ExecuteC(); err != nil {
		if cmd.Name() == "serve" || cmd.Name() == "daemon" || (cmd.Parent() != nil && cmd.Parent().Name() == "daemon") {
			os.Exit(1)
		}
		fmt.Println(err)
	}
}
