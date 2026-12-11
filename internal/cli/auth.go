package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/sirbhq/sirb/internal/logins"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

const supportedCLIs = "claude, codex, gemini, opencode"

func init() {
	auth := &cobra.Command{Use: "auth", Short: "Manage Provider Logins in the keychain"}

	add := &cobra.Command{
		Use:   "add <cli>",
		Short: "Save a Provider Login (secret is read with echo off)",
		Args:  cobra.ExactArgs(1),
		RunE:  runAuthAdd,
	}
	add.Flags().String("env", "", "env var the secret is injected as (overrides the default)")

	ls := &cobra.Command{
		Use:   "ls",
		Short: "List saved Provider Logins (never prints secrets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			names, err := logins.List()
			if err != nil {
				return err
			}
			type row struct {
				CLI string `json:"cli"`
				Env string `json:"env"`
			}
			rows := []row{}
			lines := []string{}
			for _, n := range names {
				env, _, ok, err := logins.Get(n)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
				rows = append(rows, row{n, env})
				lines = append(lines, n+"  "+env)
			}
			human := strings.Join(lines, "\n")
			if human == "" {
				human = "no logins saved"
			}
			return Print(cmd, human, rows)
		},
	}

	rm := &cobra.Command{
		Use:   "rm <cli>",
		Short: "Remove a saved Provider Login",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, known := logins.DefaultEnv[args[0]]; !known {
				return unknownCLI(args[0])
			}
			err := logins.Remove(args[0])
			if errors.Is(err, logins.ErrNotFound) {
				return fmt.Errorf("no login saved for %s", args[0])
			}
			if err != nil {
				return err
			}
			return Print(cmd, "removed login for "+args[0], map[string]string{"removed": args[0]})
		},
	}

	auth.AddCommand(add, ls, rm)
	root.AddCommand(auth)
}

func unknownCLI(cli string) error {
	return fmt.Errorf("unknown CLI %q; supported: %s", cli, supportedCLIs)
}

func runAuthAdd(cmd *cobra.Command, args []string) error {
	// Root() does not reset local flags, so do it here.
	f := cmd.Flags().Lookup("env")
	defer func() { f.Value.Set(""); f.Changed = false }()

	cli := args[0]
	defEnv, known := logins.DefaultEnv[cli]
	if !known {
		return unknownCLI(cli)
	}
	env := defEnv
	if f.Changed {
		env = f.Value.String()
		if !envName.MatchString(env) {
			return fmt.Errorf("invalid --env; must match %s", envName)
		}
	}
	if env == "" {
		return fmt.Errorf("%s needs --env, e.g. --env ANTHROPIC_API_KEY", cli)
	}
	if cli == "claude" {
		fmt.Fprintln(cmd.ErrOrStderr(), "Run: claude setup-token   then paste the token here")
	}
	secret, err := readSecret(cmd)
	if err != nil {
		return err
	}
	if secret == "" {
		return errors.New("no secret entered; nothing saved")
	}
	if err := logins.Set(cli, env, secret); err != nil {
		return err
	}
	return Print(cmd, fmt.Sprintf("saved login for %s (%s)", cli, env), map[string]string{"cli": cli, "env": env})
}

// readSecret reads with echo off on a terminal, otherwise one line from stdin.
func readSecret(cmd *cobra.Command) (string, error) { return readSecretPrompt(cmd, "Secret: ") }

func readSecretPrompt(cmd *cobra.Command, prompt string) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(cmd.ErrOrStderr(), prompt)
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
