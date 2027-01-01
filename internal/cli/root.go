package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/bentsolheim/gmail-cli/internal/gmail"
	"github.com/bentsolheim/gmail-cli/pkg/version"
	"github.com/spf13/cobra"
)

// accountFlag is the account a command applies to. Empty means the default account.
var accountFlag string

var rootCmd = &cobra.Command{
	Use:     "gmail-cli",
	Short:   "A Gmail CLI tool",
	Long:    `gmail-cli is a Gmail CLI tool designed for agent/LLM consumption. It enables searching Gmail, listing results, downloading complete email threads with attachments, and creating drafts.`,
	Version: version.String(),
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// An empty value is most likely an unset variable in a script. Using the default account
		// then would read another mailbox than the script meant.
		if cmd.Flags().Changed("account") && strings.TrimSpace(accountFlag) == "" {
			return errors.New("--account is empty; give an email address, or leave it out to use the default account")
		}
		return nil
	},
}

// Execute runs the root command.
func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().StringVar(&accountFlag, "account", "", "Use the Gmail account with this `email` address (without it: the default account, see 'gmail-cli auth status')")
	rootCmd.SetVersionTemplate("{{.Name}} {{.Version}}\n")
}

// newClient creates a Gmail client for the account the command applies to.
func newClient(ctx context.Context, cmd *cobra.Command) (*gmail.Client, error) {
	// The command line is fine from here on, so the usage text would only hide the error.
	cmd.SilenceUsage = true
	return gmail.NewClient(ctx, accountFlag)
}
