package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"
)

// setUp makes a config directory with the given accounts. Their access tokens have expired, and
// the token endpoint turns every refresh token down.
func setUp(t *testing.T, defaultAccount string, accounts ...string) {
	t.Helper()
	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/token" {
			t.Errorf("unexpected request for %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error": "invalid_grant"}`)
	}))
	t.Cleanup(google.Close)

	// No command here may open a browser. With an empty PATH none can be found.
	t.Setenv("PATH", "")

	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	dir := filepath.Join(config, "gmail-cli")
	write(t, filepath.Join(dir, "credentials.json"), fmt.Sprintf(
		`{"installed": {"client_id": "id", "client_secret": "secret", "auth_uri": "%[1]s/auth", "token_uri": "%[1]s/token", "redirect_uris": ["http://localhost"]}}`, google.URL))
	write(t, filepath.Join(dir, "settings.json"), fmt.Sprintf(`{"default_account": %q}`, defaultAccount))
	for _, account := range accounts {
		write(t, filepath.Join(dir, "accounts", account+".json"),
			`{"access_token": "old", "refresh_token": "rejected", "expiry": "2020-01-01T00:00:00Z"}`)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// testContext ends a browser sign-in that should not have been started. Cobra keeps the first
// context a command gets, so all the tests share this one.
var testContext, _ = context.WithTimeout(context.Background(), 30*time.Second)

// run runs a command line and returns everything it printed.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	accountFlag = ""
	rootCmd.PersistentFlags().VisitAll(func(flag *pflag.Flag) { flag.Changed = false })
	output := &bytes.Buffer{}
	rootCmd.SetOut(output)
	rootCmd.SetErr(output)
	rootCmd.SetArgs(args)
	err := rootCmd.ExecuteContext(testContext)
	return output.String(), err
}

func TestErrors(t *testing.T) {
	setUp(t, "a@example.com", "a@example.com", "b@example.com")

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"auth", "statsu"}, `unknown command "statsu" for "gmail-cli auth"`},
		{[]string{"auth", "status", "extra"}, `unknown command "extra"`},
		{[]string{"auth", "default"}, "specify the email address"},
		{[]string{"auth", "remove", "a@example.com", "--account", "b@example.com"}, "give only one of them"},
		{[]string{"search", "x", "--account", ""}, "--account is empty"},
		{[]string{"search", "x", "--account", "c@example.com"}, "Signed-in accounts: a@example.com, b@example.com."},
		{[]string{"download", "1", "--account", "c@example.com"}, "Signed-in accounts: a@example.com, b@example.com."},
		{[]string{"search", "x"}, "gmail-cli auth --account a@example.com"},
		{[]string{"--account", "b@example.com", "search", "x"}, "gmail-cli auth --account b@example.com"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			_, err := run(t, test.args...)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error = %v, want %q in it", err, test.want)
			}
		})
	}
}

func TestStatusDefaultAndRemove(t *testing.T) {
	setUp(t, "a@example.com", "a@example.com", "b@example.com")

	for _, step := range []struct {
		args []string
		want []string
	}{
		{[]string{"auth", "status"}, []string{"a@example.com  default  needs a new sign-in", "b@example.com           needs a new sign-in"}},
		{[]string{"auth", "default", "b@example.com"}, []string{"now b@example.com"}},
		{[]string{"auth", "list"}, []string{"b@example.com  default"}},
		{[]string{"auth", "remove", "b@example.com"}, []string{"Removed b@example.com", "It was the default"}},
		{[]string{"auth", "remove", "--account", "a@example.com"}, []string{"Removed a@example.com"}},
		{[]string{"auth", "status"}, []string{"No accounts are signed in"}},
	} {
		output, err := run(t, step.args...)
		if err != nil {
			t.Fatalf("%v: %v", step.args, err)
		}
		for _, want := range step.want {
			if !strings.Contains(output, want) {
				t.Errorf("%v printed %q, want %q in it", step.args, output, want)
			}
		}
	}
}
