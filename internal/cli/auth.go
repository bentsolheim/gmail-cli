package cli

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/bentsolheim/gmail-cli/internal/auth"
	"github.com/spf13/cobra"
)

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Sign in to a Gmail account, or manage the signed-in accounts",
	Long: `Add a Gmail account, or sign in again to one that no longer works. Opens a browser.

The account is named after the email address you sign in to, and the other accounts stay signed in.
With --account, nothing is saved if you pick a different account in the browser.

The first account becomes the default, which commands use when --account is not given.

Examples:
  gmail-cli auth
  gmail-cli auth --account you@example.com
  gmail-cli auth status
  gmail-cli auth default you@example.com
  gmail-cli auth remove you@example.com`,
	Args: cobra.NoArgs,
	RunE: runAuth,
}

var authStatusCmd = &cobra.Command{
	Use:     "status",
	Aliases: []string{"list"},
	Short:   "List the signed-in accounts and check that they work",
	Long: `List the signed-in accounts and ask Google whether each of them still works.
Never opens a browser. With --account, only that account is checked.`,
	Args: cobra.NoArgs,
	RunE: runAuthStatus,
}

var authDefaultCmd = &cobra.Command{
	Use:   "default <email>",
	Short: "Choose the account that commands use without --account",
	Args:  cobra.MaximumNArgs(1),
	RunE:  runAuthDefault,
}

var authRemoveCmd = &cobra.Command{
	Use:   "remove <email>",
	Short: "Delete the saved sign-in of an account",
	Long: `Delete the saved sign-in of an account from this computer.

Google still lists the app under the account's third-party connections. Take the access away at
https://myaccount.google.com/connections if you no longer want it there.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runAuthRemove,
}

func init() {
	authCmd.AddCommand(authStatusCmd, authDefaultCmd, authRemoveCmd)
	rootCmd.AddCommand(authCmd)
}

func runAuth(cmd *cobra.Command, args []string) error {
	manager, err := newManager(cmd)
	if err != nil {
		return err
	}
	account, isDefault, err := manager.SignIn(cmd.Context(), accountFlag)
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Successfully authenticated as: %s\n", account)
	if isDefault {
		fmt.Fprintln(out, "This is the default account.")
	} else {
		fmt.Fprintf(out, "Use it with --account %s, or make it the default with: gmail-cli auth default %s\n", account, account)
	}
	return nil
}

func runAuthStatus(cmd *cobra.Command, args []string) error {
	manager, err := newManager(cmd)
	if err != nil {
		return err
	}
	statuses, err := manager.Statuses(cmd.Context(), accountFlag)
	if err != nil {
		return err
	}
	return printStatuses(cmd.OutOrStdout(), statuses)
}

func printStatuses(out io.Writer, statuses []auth.Status) error {
	if len(statuses) == 0 {
		fmt.Fprintln(out, "No accounts are signed in. Run: gmail-cli auth")
		return nil
	}

	table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, status := range statuses {
		marker := ""
		if status.Default {
			marker = "default"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", status.Account, marker, describeState(status.Err))
	}
	return table.Flush()
}

func describeState(err error) string {
	var signInNeeded *auth.SignInNeededError
	switch {
	case err == nil:
		return "signed in"
	case errors.As(err, &signInNeeded):
		return fmt.Sprintf("needs a new sign-in (%s). Run: gmail-cli auth --account %s", signInNeeded.Reason, signInNeeded.Account)
	default:
		return fmt.Sprintf("could not be checked (%v)", err)
	}
}

func runAuthDefault(cmd *cobra.Command, args []string) error {
	account, err := accountArgument(args)
	if err != nil {
		return err
	}
	manager, err := newManager(cmd)
	if err != nil {
		return err
	}
	account, err = manager.SetDefault(cmd.Context(), account)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "The default account is now %s.\n", account)
	return nil
}

func runAuthRemove(cmd *cobra.Command, args []string) error {
	account, err := accountArgument(args)
	if err != nil {
		return err
	}
	manager, err := newManager(cmd)
	if err != nil {
		return err
	}
	account, wasDefault, err := manager.Remove(cmd.Context(), account)
	if err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Removed %s.\n", account)
	if wasDefault {
		fmt.Fprintln(out, "It was the default account. Choose another with: gmail-cli auth default <email>")
	}
	return nil
}

// accountArgument takes the account from the argument or from --account.
func accountArgument(args []string) (string, error) {
	switch {
	case len(args) == 0 && accountFlag == "":
		return "", errors.New("specify the email address of the account")
	case len(args) == 0:
		return accountFlag, nil
	case accountFlag != "" && accountFlag != args[0]:
		return "", fmt.Errorf("the argument says %s and --account says %s; give only one of them", args[0], accountFlag)
	default:
		return args[0], nil
	}
}

func newManager(cmd *cobra.Command) (*auth.Manager, error) {
	// The command line is fine from here on, so the usage text would only hide the error.
	cmd.SilenceUsage = true
	return auth.NewManager()
}
