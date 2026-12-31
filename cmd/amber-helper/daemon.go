package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/adrg/xdg"
	"github.com/appleton/amber/pkg/amber-helper/server"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/spf13/cobra"
)

func daemonCommand() *cobra.Command {
	var addr string
	opts := server.ServeOptions{Daemon: true}
	cmd := &cobra.Command{Use: "daemon", Short: "Run the paired v2 helper service", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ip, port, err := net.SplitHostPort(addr)
			if err != nil {
				return err
			}
			opts.ListenIP = ip
			opts.Port, err = strconv.Atoi(port)
			if err != nil || opts.Port < 1 || opts.Port > 65535 {
				return fmt.Errorf("listen port must be between 1 and 65535")
			}
			// xdg caches its paths at package initialization. Reload once before
			// constructing the daemon's repositories and launching providers.
			dir, err := filepath.Abs(opts.StateDir)
			if err != nil {
				return err
			}
			opts.TerminalXDG = map[string]string{}
			for key, sub := range map[string]string{"XDG_STATE_HOME": "state", "XDG_CONFIG_HOME": "config", "XDG_CACHE_HOME": "cache", "XDG_DATA_HOME": "data"} {
				opts.TerminalXDG[key] = identity.Getenv(key)
				if err := os.Setenv(key, filepath.Join(dir, sub)); err != nil {
					return err
				}
			}
			xdg.Reload()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			err = server.Serve(ctx, opts)
			if ctx.Err() != nil && errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}}
	cmd.PersistentFlags().StringVar(&opts.StateDir, "state-dir", daemonStateDir(), "private daemon profile")
	cmd.Flags().StringVar(&addr, "listen", ":8737", "[IP]:port on the selected interface")
	cmd.Flags().BoolVar(&opts.Tailscale, "tailscale", true, "use Tailscale IP and certificate (false selects loopback TLS)")
	cmd.Flags().StringVar(&opts.TerminalShell, "terminal-shell", "", "absolute path to the interactive terminal shell (default: account login shell)")
	cmd.Flags().StringVar(&opts.AgentConfig, "agent-config", "", "agent configuration JSON (default STATE/assistant.json)")
	cmd.AddCommand(&cobra.Command{Use: "init", Short: "Create a private profile and starter assistant.json", Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error { return server.InitDaemonProfile(opts.StateDir) },
	})
	for _, action := range []struct {
		use, description string
		args             cobra.PositionalArgs
	}{
		{"code", "Print a single-use enrollment code", cobra.NoArgs},
		{"doctor", "Report the running daemon terminal and agent environment", cobra.NoArgs},
		{"devices", "List enrolled devices", cobra.NoArgs},
		{"revoke DEVICE_ID", "Revoke a device and disconnect its sockets", cobra.ExactArgs(1)},
	} {
		cmd.AddCommand(&cobra.Command{
			Use: action.use, Short: action.description, Args: action.args,
			RunE: func(cmd *cobra.Command, args []string) error { return runOperator(cmd, args, opts.StateDir) },
		})
	}
	return cmd
}

func runOperator(cmd *cobra.Command, args []string, dir string) error {
	method, path := http.MethodPost, "/"+cmd.Name()
	switch cmd.Name() {
	case "devices", "doctor":
		method = http.MethodGet
	case "revoke":
		path += "/" + url.PathEscape(args[0])
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", filepath.Join(dir, "operator.sock"))
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(cmd.Context(), method, "http://operator"+path, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("operator request: %s: %s", resp.Status, body)
	}
	if cmd.Name() == "revoke" {
		var remaining json.RawMessage
		var status struct {
			LiveTerminals []string `json:"liveTerminals"`
		}
		for _, check := range []struct {
			path string
			out  any
		}{{"/devices", &remaining}, {"/doctor", &status}} {
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, "http://operator"+check.path, nil)
			if err != nil {
				return err
			}
			response, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("device revoked; checking %s: %w", check.path, err)
			}
			err = json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(check.out)
			response.Body.Close()
			if err != nil || response.StatusCode != http.StatusOK {
				return fmt.Errorf("device revoked; could not read %s", check.path)
			}
		}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"remainingDevices": remaining, "liveTerminals": status.LiveTerminals})
	}
	_, err = io.Copy(cmd.OutOrStdout(), resp.Body)
	return err
}

func daemonStateDir() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return identity.ExistingPath(filepath.Join(home, "Library", "Application Support", "Amber Helper Daemon"), filepath.Join(home, "Library", "Application Support", "Camber Helper Daemon"))
	}
	state := identity.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		state = filepath.Join(home, ".local", "state")
	}
	return identity.ExistingPath(filepath.Join(state, "amber-helper-daemon"), filepath.Join(state, "camber-helper-daemon"))
}
