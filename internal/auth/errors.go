package auth

import (
	"fmt"
	"strings"
)

// SignInNeededError says that an account cannot be used until somebody signs in to it again.
type SignInNeededError struct {
	Account string
	Reason  string
}

func (e *SignInNeededError) Error() string {
	return fmt.Sprintf("%s needs a new sign-in (%s). Run: gmail-cli auth --account %s", e.Account, e.Reason, e.Account)
}

// UnknownAccountError says that the chosen account is not signed in.
type UnknownAccountError struct {
	Account  string
	Accounts []string
}

func (e *UnknownAccountError) Error() string {
	return fmt.Sprintf("account %q is not signed in. %s To add it, run: gmail-cli auth --account %s",
		e.Account, describeAccounts(e.Accounts), e.Account)
}

// WrongAccountError says that the browser sign-in ended on another account than the one asked for.
type WrongAccountError struct {
	Wanted string
	Got    string
}

func (e *WrongAccountError) Error() string {
	return fmt.Sprintf("you signed in as %s, but --account asked for %s. Nothing was saved. "+
		"Run the command again and choose %s in the browser, or run this to add the other account: gmail-cli auth --account %s",
		e.Got, e.Wanted, e.Wanted, e.Got)
}

func describeAccounts(accounts []string) string {
	if len(accounts) == 0 {
		return "No accounts are signed in."
	}
	return fmt.Sprintf("Signed-in accounts: %s.", strings.Join(accounts, ", "))
}
