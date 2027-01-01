package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/bentsolheim/gmail-cli/internal/gmail"
	"github.com/spf13/cobra"
)

var (
	draftTo      []string
	draftCc      []string
	draftBcc     []string
	draftSubject string
	draftReplyTo string
	draftNoQuote bool
	draftAttach  []string
)

var draftCmd = &cobra.Command{
	Use:   "draft",
	Short: "Manage Gmail drafts",
	Long:  `Create and manage Gmail drafts.`,
}

var draftCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new Gmail draft from markdown on stdin",
	Long: `Create a new Gmail draft from markdown input on stdin.

The markdown body is read from stdin and converted to both plain text
and HTML for multipart email display. The draft is saved but NOT sent.

Heading convention:
  #    → extracted as email subject (removed from body)
  ##   → primary heading
  ###  → secondary heading
  ####+ → same style as ###

If --subject is provided, it overrides any # heading in the markdown.
If neither --subject nor a # heading is present, an error is returned
(unless --reply-to is used, which defaults to "Re: <original subject>").

Reply drafts:
  Use --reply-to <thread-id> to create a reply within an existing thread.
  The original message is included below a separator line by default.
  Use --no-quote to omit the original message.

  Note: a blockquote style was considered for quoting but rejected in favor
  of a separator line with attribution, which renders more cleanly in Gmail.

Attachments:
  Use --attach <file> once per file. The file keeps its name, and its type
  follows from the extension. Gmail allows 25 MB of attachments per message.

Examples:
  gmail-cli draft create --to a@x.com < email.md
  echo "# Subject\n\nBody" | gmail-cli draft create --to user@example.com
  gmail-cli draft create --to a@x.com --subject "Override" < email.md
  echo "Thanks" | gmail-cli draft create --to a@x.com --reply-to <thread-id>
  gmail-cli draft create --to a@x.com --attach report.pdf --attach data.csv < email.md`,
	RunE: runDraftCreate,
}

func init() {
	draftCreateCmd.Flags().StringSliceVar(&draftTo, "to", nil, "Recipient email address (can be specified multiple times)")
	draftCreateCmd.Flags().StringSliceVar(&draftCc, "cc", nil, "CC recipient (can be specified multiple times)")
	draftCreateCmd.Flags().StringSliceVar(&draftBcc, "bcc", nil, "BCC recipient (can be specified multiple times)")
	draftCreateCmd.Flags().StringVar(&draftSubject, "subject", "", "Email subject line")
	draftCreateCmd.Flags().StringVar(&draftReplyTo, "reply-to", "", "Thread ID to reply to")
	draftCreateCmd.Flags().BoolVar(&draftNoQuote, "no-quote", false, "Omit original message when replying")
	draftCreateCmd.Flags().StringArrayVar(&draftAttach, "attach", nil, "File to attach (can be specified multiple times)")
	_ = draftCreateCmd.MarkFlagRequired("to")

	draftCmd.AddCommand(draftCreateCmd)
	rootCmd.AddCommand(draftCmd)
}

func runDraftCreate(cmd *cobra.Command, args []string) error {
	// Detect if stdin has piped content
	stat, err := os.Stdin.Stat()
	if err != nil {
		return fmt.Errorf("failed to check stdin: %w", err)
	}
	if (stat.Mode() & os.ModeCharDevice) != 0 {
		return fmt.Errorf("no input on stdin; pipe markdown content, e.g.:\n  echo '**Hello**' | gmail-cli draft create --to user@example.com --subject \"Test\"")
	}

	body, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("failed to read stdin: %w", err)
	}
	markdownBody := strings.TrimSpace(string(body))
	if markdownBody == "" {
		return fmt.Errorf("stdin was empty; provide markdown content for the email body")
	}

	// Strip # heading from body (used as subject if no --subject flag)
	extracted, remaining := gmail.ExtractSubject(markdownBody)
	if extracted != "" {
		markdownBody = remaining
	}

	attachments, err := readAttachments(draftAttach)
	if err != nil {
		return err
	}

	ctx := context.Background()
	client, err := newClient(ctx, cmd)
	if err != nil {
		return err
	}

	// Build reply context if --reply-to is set
	var reply *gmail.ReplyContext
	if draftReplyTo != "" {
		reply, err = client.GetReplyContext(ctx, draftReplyTo)
		if err != nil {
			return err
		}
		if draftNoQuote {
			reply.QuotedPlain = ""
			reply.QuotedHTML = ""
		}
	}

	// Determine subject: --subject flag > # heading > Re: original (for replies)
	subject := draftSubject
	if subject == "" {
		subject = extracted
	}
	if subject == "" && reply != nil {
		subject = reply.Subject
		if !strings.HasPrefix(strings.ToLower(subject), "re:") {
			subject = "Re: " + subject
		}
	}
	if subject == "" {
		return fmt.Errorf("no --subject flag, no '# Title' heading, and no --reply-to thread to derive subject from")
	}

	result, err := client.CreateDraft(ctx, draftTo, draftCc, draftBcc, subject, markdownBody, reply, attachments)
	if err != nil {
		return err
	}

	fmt.Println("Draft created successfully.")
	fmt.Printf("Draft ID: %s\n", result.DraftID)
	for _, attachment := range attachments {
		fmt.Printf("Attached: %s (%d bytes)\n", attachment.Filename, len(attachment.Data))
	}
	fmt.Printf("View in Gmail: https://mail.google.com/mail/?authuser=%s#drafts\n", url.QueryEscape(client.Account()))

	return nil
}

// readAttachments reads the files to attach, and refuses more than Gmail allows in one message.
func readAttachments(paths []string) ([]gmail.DraftAttachment, error) {
	var attachments []gmail.DraftAttachment
	total := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("failed to read attachment: %w", err)
		}
		total += len(data)
		attachments = append(attachments, gmail.DraftAttachment{Filename: filepath.Base(path), Data: data})
	}
	if total > gmail.MaxAttachmentBytes {
		return nil, fmt.Errorf("the attachments are %d bytes together; Gmail allows %d", total, gmail.MaxAttachmentBytes)
	}
	return attachments, nil
}
