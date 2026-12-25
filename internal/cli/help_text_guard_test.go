package cli_test

import (
	"regexp"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/fivetwenty-io/proxmox-cli/internal/cli"
	"github.com/fivetwenty-io/proxmox-cli/internal/persona"
)

// walkAllCommands visits every command of every persona.
func walkAllCommands(t *testing.T, visit func(*cobra.Command)) {
	t.Helper()

	for _, name := range []string{"pmx", "pve", "pbs", "pdm"} {
		root, cleanup := cli.NewRootCmd(name)
		t.Cleanup(cleanup)
		cli.AddGroups(root, &cli.Deps{}, persona.Factories(name))

		var walk func(*cobra.Command)
		walk = func(c *cobra.Command) {
			visit(c)
			for _, sub := range c.Commands() {
				walk(sub)
			}
		}
		walk(root)
	}
}

// Single quotes stop shell expansion, so an example that single-quotes a
// variable sets that literal text as the password. --proxy-password is exempt
// because pmx resolves it as a secret reference.
func TestCommandTree_PasswordExamplesExpandVariables(t *testing.T) {
	literal := regexp.MustCompile(`(--(new-|confirmation-)?password[ =]+|echo +)'\$`)

	var offenders []string
	walkAllCommands(t, func(c *cobra.Command) {
		if literal.MatchString(c.Example) {
			offenders = append(offenders, c.CommandPath())
		}
	})

	require.Empty(t, offenders)
}

func TestCommandTree_HelpSentencesAreSeparated(t *testing.T) {
	runOn := regexp.MustCompile(`[a-z)]\.(The|This|It|A|An|Pass|Use|Runs|Without|When|If|With) `)

	var offenders []string
	walkAllCommands(t, func(c *cobra.Command) {
		if m := runOn.FindString(c.Long); m != "" {
			offenders = append(offenders, c.CommandPath()+": "+m)
		}
	})

	require.Empty(t, offenders)
}
