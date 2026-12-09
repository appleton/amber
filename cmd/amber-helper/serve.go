package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/appleton/camber/pkg/camber-helper/server"
)

func serveCommand() *cobra.Command {
	var opts server.ServeOptions
	cmd := &cobra.Command{
		Use:          "serve",
		Short:        "Serve owned conversations on loopback",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err := server.Serve(ctx, opts)
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		},
	}
	cmd.Flags().StringVar(&opts.StateDir, "state-dir", "", "private state directory for this helper")
	cmd.Flags().IntVar(&opts.Port, "port", server.DefaultServePort, "loopback port")
	cmd.Flags().StringVar(&opts.WebOrigin, "web-origin", "", "allowed browser origin")
	cmd.Flags().StringVar(&opts.SeedID, "seed", "", "conversation ID to seed")
	cmd.Flags().StringVar(&opts.Agent, "agent", "", "configured agent for the seeded conversation")
	cmd.Flags().StringVar(&opts.Workspace, "workspace", "", "absolute workspace path for the seeded conversation")
	return cmd
}
