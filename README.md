# gmail-cli

A read-only Gmail CLI tool designed for agent/LLM consumption. Search Gmail, list results, and download complete email threads with attachments.

## Installation

```bash
go install github.com/bentsolheim/gmail-cli/cmd/gmail-cli@latest
```

Or build from source:

```bash
git clone https://github.com/bentsolheim/gmail-cli.git
cd gmail-cli
make install
```

## Setup

### 1. Create Google Cloud Project

1. Go to [Google Cloud Console](https://console.cloud.google.com/)
2. Create a new project (or select existing)
3. Enable the **Gmail API**:
   - Go to APIs & Services > Library
   - Search for "Gmail API"
   - Click Enable

### 2. Create OAuth Credentials

1. Go to APIs & Services > Credentials
2. Click "Create Credentials" > "OAuth client ID"
3. Select "Desktop app" as the application type
4. Name it (e.g., "gmail-cli")
5. Download the JSON file

### 3. Configure gmail-cli

```bash
mkdir -p ~/.config/gmail-cli
mv ~/Downloads/client_secret_*.json ~/.config/gmail-cli/credentials.json
```

### 4. Authenticate

```bash
gmail-cli auth
```

This opens a browser for Google authorization. The account is named after the email address you sign in to, and the first one becomes the default account.

If the OAuth consent screen of your Google Cloud project has user type "External" and publishing status "Testing", Google ends every sign-in after 7 days. Set the status to "In production" under Google Auth Platform > Audience to avoid that.

## Usage

### Search for emails

```bash
# Basic search
gmail-cli search "from:felipe subject:conversion"

# With Gmail search operators
gmail-cli search "after:2025/12/01 has:attachment"
gmail-cli search "is:unread from:me"
gmail-cli search "label:important newer_than:7d"
```

Output:
```
[1] Dec 11 | Felipe Garcia | Re: Conversion factors (3 messages, 2 attachments)
[2] Dec 10 | Felipe Garcia | Meeting notes (1 message)
[3] Dec 9  | Felipe, Sarah | Project update (5 messages, 1 attachment)
```

### Interactive search and download

```bash
gmail-cli search "from:felipe" --interactive
```

Search results are displayed, then you're prompted to select a thread to download.

### Download a thread

```bash
# Download with attachments
gmail-cli download <thread-id> --output-dir ./emails

# Download text only
gmail-cli download <thread-id> --no-attachments
```

Output:
```
Subject: Re: Conversion factors
Participants: felipe@example.com, you@gmail.com
Date Range: Dec 9-11, 2025

--- Message 1 (Dec 9, 10:30 AM) ---
From: Felipe <felipe@example.com>
Hey, here are the conversion factors...

--- Message 2 (Dec 9, 2:15 PM) ---
From: You <you@gmail.com>
Thanks! I'll review these.

Attachments:
- conversion_factors.xlsx (saved to: ./emails/conversion_factors.xlsx)
```

## Accounts

Several accounts can be signed in at the same time. Run `gmail-cli auth` once for each of them:

```bash
gmail-cli auth                              # choose the account in the browser
gmail-cli auth --account you@example.com    # fails if you pick another account in the browser
```

Every command takes `--account`. Without it, the default account is used:

```bash
gmail-cli search "from:felipe" --account you@example.com
gmail-cli download <thread-id> --account you@example.com --output-dir ./emails
```

A thread ID belongs to one mailbox, so use the same account for `download` as for `search`. An account that is not signed in gives an error with the ones that are. gmail-cli never tries another account instead.

```bash
gmail-cli auth status                      # list the accounts and check that they work
gmail-cli auth default you@example.com     # choose the default account
gmail-cli auth remove you@example.com      # delete the saved sign-in
```

```
me@gmail.com     default  signed in
you@example.com           needs a new sign-in (Google no longer accepts the saved one). Run: gmail-cli auth --account you@example.com
```

Removing the default account leaves no default until you choose one.

### How long a sign-in lasts

Google's access tokens last one hour. gmail-cli renews them by itself and saves the result. A new sign-in is needed only when Google no longer accepts the saved one, for example because the password was changed, the access was taken away or the account was not used for six months. The command then stops with an error that says what to run. Only `gmail-cli auth` opens a browser.

### Upgrading from a version with one account

The sign-in in `~/.config/gmail-cli/token.json` becomes an account the first time you run a command that needs it, and the file is removed. If Google no longer accepts that sign-in, run `gmail-cli auth`. Older versions of gmail-cli cannot use the new files and will ask you to sign in again.

Copying another token file to `token.json` no longer switches account. gmail-cli adds it as an account of its own, and if it is not the default account, it stops and asks you to use `--account`.

Other files in the folder, such as `token.*.json` copies you made yourself, are not read or changed.

## Gmail Search Syntax

gmail-cli uses Gmail's native search syntax. Common operators:

| Operator | Example | Description |
|----------|---------|-------------|
| `from:` | `from:felipe` | Sender |
| `to:` | `to:me` | Recipient |
| `subject:` | `subject:meeting` | Subject line |
| `has:attachment` | `has:attachment` | Has attachments |
| `after:` | `after:2025/12/01` | After date |
| `before:` | `before:2025/12/31` | Before date |
| `newer_than:` | `newer_than:7d` | Within last N days |
| `older_than:` | `older_than:1m` | Older than N months |
| `is:unread` | `is:unread` | Unread messages |
| `label:` | `label:important` | Has label |

Combine operators: `from:felipe after:2025/12/01 has:attachment`

## Commands

| Command | Description |
|---------|-------------|
| `gmail-cli auth` | Sign in to an account, in the browser |
| `gmail-cli auth status` | List the signed-in accounts and check them (also `auth list`) |
| `gmail-cli auth default <email>` | Choose the default account |
| `gmail-cli auth remove <email>` | Delete the saved sign-in of an account |
| `gmail-cli search <query>` | Search threads (up to 25 results) |
| `gmail-cli search <query> -i` | Interactive: search, select, download |
| `gmail-cli download <id> -o <dir>` | Download thread with attachments |
| `gmail-cli download <id> --no-attachments` | Download thread text only |
| `gmail-cli draft create --to <email>` | Create a draft from markdown on stdin |

All commands take `--account <email>`.

## Configuration

Configuration is stored in `~/.config/gmail-cli/`:

- `credentials.json` - OAuth client credentials (you provide)
- `accounts/<email>.json` - OAuth access and refresh tokens, one file per account (auto-generated)
- `settings.json` - the default account (auto-generated)

The tool asks for the Gmail API scopes `gmail.readonly` and `gmail.compose`. The second one is for drafts.

## License

MIT
