package pdm

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	pdmaccess "github.com/fivetwenty-io/proxmox-apiclient-go/v3/pkg/pdm/access"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/output"
	"github.com/fivetwenty-io/proxmox-cli/internal/redact"
)

// passwordError is an error whose text has had the passwords removed.
type passwordError struct {
	msg string
	err error
}

func (e *passwordError) Error() string { return e.msg }

// Unwrap keeps the cause available to errors.Is and errors.As.
func (e *passwordError) Unwrap() error { return e.err }

// hiddenPrompter asks for secrets on the error stream. A terminal reads them
// without echo, and piped input supplies one line for each.
type hiddenPrompter struct {
	cmd   *cobra.Command
	lines *bufio.Reader
}

// read returns one secret. End of input reads as an empty secret.
func (p *hiddenPrompter) read(prompt string) (string, error) {
	_, _ = fmt.Fprint(p.cmd.ErrOrStderr(), prompt)

	if f, ok := p.cmd.InOrStdin().(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		secret, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(p.cmd.ErrOrStderr())
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		return strings.TrimRight(string(secret), "\r\n"), nil
	}

	if p.lines == nil {
		p.lines = bufio.NewReader(p.cmd.InOrStdin())
	}
	line, err := p.lines.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// newUserPasswdCmd builds `pmx pdm user passwd <userid>` (PUT /access/password).
func newUserPasswdCmd() *cobra.Command {
	var password, confirmationPassword string
	cmd := &cobra.Command{
		Use:   "passwd <userid>",
		Short: "Change a user's password",
		Long: "Change a user's password. Everybody may change their own password. Changing " +
			"another user's password needs Access.Modify on /access/users, and only the superuser may " +
			"change the password of a pam realm user. The server also wants your current password " +
			"unless you are root@pam. API tokens cannot change passwords, so use a context that logs " +
			"in as a user.\n\nLeave out --password to be asked for the new password and then your " +
			"current password without echo, or pipe them in as two lines. An empty current password " +
			"is not sent.",
		Example: `  pmx pdm user passwd alice@pdm
  printf '%s\n%s\n' "$NEW_PASSWORD" "$CURRENT_PASSWORD" | pmx pdm user passwd alice@pdm
  pmx pdm user passwd alice@pdm --password "$NEW_PASSWORD"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			deps := cli.GetDeps(cmd)
			userid := args[0]

			if !cmd.Flags().Changed("password") {
				prompter := &hiddenPrompter{cmd: cmd}
				var err error
				if password, err = prompter.read("New password: "); err != nil {
					return err
				}
				if password != "" && !cmd.Flags().Changed("confirmation-password") {
					confirmationPassword, err = prompter.read("Current password (empty if you are root@pam): ")
					if err != nil {
						return err
					}
				}
			}
			if password == "" {
				return fmt.Errorf("a non-empty password is required")
			}

			params := &pdmaccess.UpdatePasswordParams{Userid: userid, Password: password}
			if confirmationPassword != "" {
				params.ConfirmationPassword = new(confirmationPassword)
			}

			if err := deps.PDM.Access.UpdatePassword(cmd.Context(), params); err != nil {
				wrapped := fmt.Errorf("change password for user %q: %w", userid, err)
				msg := redact.Line(redact.Line(wrapped.Error(), password), confirmationPassword)
				return &passwordError{msg: msg, err: wrapped}
			}

			res := output.Result{Message: fmt.Sprintf("Password for user %q changed.", userid)}
			return deps.Out.Render(cmd.OutOrStdout(), res, deps.Format)
		},
	}
	f := cmd.Flags()
	f.StringVar(&password, "password", "", "new password (asked for without echo when left out)")
	f.StringVar(&confirmationPassword, "confirmation-password", "",
		"your current password, needed unless you are root@pam")
	return cmd
}
