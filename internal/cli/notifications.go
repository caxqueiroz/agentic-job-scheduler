package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"golang.org/x/term"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const notificationsUsage = `usage: ajs notifications <command> [flags]

commands:
  show                          show the Slack alert settings
  slack set [--events E,E] [--jobs J,J] [--url-file PATH]
                                set the Slack webhook and the alerts to send
  slack delete                  remove the Slack webhook (alerts not yet sent are dropped)
  test                          post a test alert to the Slack webhook

The webhook URL is read from --url-file or from stdin, never from an
argument, so it stays out of shell history and process lists. Events:
run_late, run_failed, calendar_coverage_ending (default: all three).
Every command needs scope admin and takes --api URL and --json.
`

const notificationsSlackSetUsage = `usage: ajs notifications slack set [--events run_late,run_failed] [--jobs a,b] [--url-file PATH] [--api URL] [--json]
  Set the namespace's Slack incoming webhook, replacing earlier settings.
  The URL (https://hooks.slack.com/services/...) is the first line of
  --url-file, or of stdin; it is never an argument. --events limits the
  alerts (default: run_late, run_failed and calendar_coverage_ending);
  --jobs limits run alerts to those jobs (default: every job).
`

// notificationEvents are the alerts a webhook gets when none are chosen.
var notificationEvents = []string{"run_late", "run_failed", "calendar_coverage_ending"}

const maxWebhookURLLen = 2048

// notificationsCmd runs ajs notifications <command>.
func notificationsCmd(ctx context.Context, c *cmdEnv, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		w, code := c.stderr, exitUsage
		if len(args) > 0 {
			w, code = c.stdout, exitOK
		}
		_, _ = fmt.Fprint(w, notificationsUsage)
		return code
	}
	sub, rest := args[0], args[1:]
	if sub == "slack" {
		if len(rest) == 0 || (rest[0] != "set" && rest[0] != "delete") {
			c.usageText = notificationsUsage
			return c.usageFailure("want: ajs notifications slack set|delete")
		}
		c.name = "notifications slack " + rest[0]
		if rest[0] == "set" {
			return notificationsSlackSet(ctx, c, rest[1:])
		}
		return notificationsSlackDelete(ctx, c, rest[1:])
	}
	run, ok := map[string]func(context.Context, *cmdEnv, []string) int{
		"show": notificationsShow,
		"test": notificationsTest,
	}[sub]
	if !ok {
		c.usageText = notificationsUsage
		return c.usageFailure(fmt.Sprintf("unknown notifications command %q", sub))
	}
	c.name = "notifications " + sub
	return run(ctx, c, rest)
}

func notificationsShow(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(notificationsUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.notifications.GetNotificationSettings(ctx, connect.NewRequest(&ajsv1.GetNotificationSettingsRequest{}))
	if err != nil {
		return c.fail(err)
	}
	return c.printNotifications(notificationsFromProto(resp.Msg.GetSettings()))
}

func notificationsSlackSet(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(notificationsSlackSetUsage)
	events := fs.String("events", "", "alerts to send, comma-separated (default: all)")
	jobs := fs.String("jobs", "", "limit run alerts to these jobs, comma-separated (default: all)")
	urlFile := fs.String("url-file", "", "file whose first line is the webhook URL (default: stdin)")
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	url, err := c.readWebhookURL(*urlFile)
	if err != nil {
		return c.fail(err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.notifications.SetSlackWebhook(ctx, connect.NewRequest(&ajsv1.SetSlackWebhookRequest{
		Url: url, Events: splitList(*events), Jobs: splitList(*jobs),
	}))
	if err != nil {
		return c.fail(err)
	}
	return c.printNotifications(notificationsFromProto(resp.Msg.GetSettings()))
}

// notificationsSlackDelete removes the webhook. Nothing set is already
// deleted, so not_found is success.
func notificationsSlackDelete(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(notificationsUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	if _, err := cl.notifications.DeleteSlackWebhook(ctx, connect.NewRequest(&ajsv1.DeleteSlackWebhookRequest{})); err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		return c.fail(err)
	}
	return c.printNotifications(notificationsView{Events: []string{}, Jobs: []string{}})
}

func notificationsTest(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(notificationsUsage)
	if _, ok := c.parse(fs, args, 0); !ok {
		return c.parseExit
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.notifications.SendTestNotification(ctx, connect.NewRequest(&ajsv1.SendTestNotificationRequest{}))
	if err != nil {
		return c.fail(err)
	}
	v := testNotificationView{SlackStatus: int(resp.Msg.GetSlackStatus())}
	if c.json {
		c.printJSON(v)
	} else {
		writeTestNotification(c.stdout, v)
	}
	return exitOK
}

// readWebhookURL reads the URL from path or, without one, from stdin: the
// first line, trimmed. Errors never include the text read.
func (c *cmdEnv) readWebhookURL(path string) (string, error) {
	var line string
	switch {
	case path != "":
		f, err := os.Open(path)
		if err != nil {
			return "", fmt.Errorf("read --url-file: %w", err)
		}
		defer func() { _ = f.Close() }()
		if line, err = firstLine(f); err != nil {
			return "", fmt.Errorf("read --url-file %s: %w", path, err)
		}
	default:
		if f, ok := c.env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			_, _ = fmt.Fprint(c.stderr, "Paste the Slack webhook URL, then press Enter:\n")
			b, err := term.ReadPassword(int(f.Fd()))
			if err != nil {
				return "", fmt.Errorf("read the webhook URL: %w", err)
			}
			line = string(b)
		} else {
			var err error
			if line, err = firstLine(c.env.Stdin); err != nil {
				return "", fmt.Errorf("read the webhook URL from stdin: %w", err)
			}
		}
	}
	url := strings.TrimSpace(line)
	if url == "" {
		return "", usageErr("no webhook URL: pipe it to stdin or give --url-file")
	}
	return url, nil
}

func firstLine(r io.Reader) (string, error) {
	limited := io.LimitReader(r, maxWebhookURLLen+1)
	line, err := bufio.NewReader(limited).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	if len(line) > maxWebhookURLLen {
		return "", usageErr("the webhook URL is longer than %d bytes", maxWebhookURLLen)
	}
	return line, nil
}

// splitList splits a comma-separated flag, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---- output -------------------------------------------------------------

type notificationsView struct {
	SlackSet  bool     `json:"slack_set"`
	SlackHost string   `json:"slack_host,omitempty"`
	Events    []string `json:"events"`
	Jobs      []string `json:"jobs"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

type testNotificationView struct {
	SlackStatus int `json:"slack_status"`
}

func notificationsFromProto(s *ajsv1.NotificationSettings) notificationsView {
	v := notificationsView{
		SlackSet: s.GetSlackSet(), SlackHost: s.GetSlackHost(),
		Events: append([]string{}, s.GetEvents()...), Jobs: append([]string{}, s.GetJobs()...),
	}
	if s.GetUpdatedAt() != nil {
		v.UpdatedAt = s.GetUpdatedAt().AsTime().UTC().Format("2006-01-02T15:04:05Z")
	}
	return v
}

func (c *cmdEnv) printNotifications(v notificationsView) int {
	if c.json {
		c.printJSON(v)
	} else {
		writeNotifications(c.stdout, v)
	}
	return exitOK
}

// listText is the items comma-separated, or "all" when none are chosen.
func listText(items []string) string {
	if len(items) == 0 {
		return "all"
	}
	return strings.Join(items, ", ")
}

// eventsText is "all" when every event is selected, as the API returns for
// the default.
func eventsText(events []string) string {
	sorted := slices.Sorted(slices.Values(events))
	if len(events) == 0 || slices.Equal(sorted, slices.Sorted(slices.Values(notificationEvents))) {
		return "all"
	}
	return strings.Join(events, ", ")
}

func writeNotifications(w io.Writer, v notificationsView) {
	if !v.SlackSet {
		_, _ = fmt.Fprintln(w, "Slack: not set")
		return
	}
	_, _ = fmt.Fprintf(w, "Slack: set (%s)\nEvents: %s\nJobs: %s\n", v.SlackHost, eventsText(v.Events), listText(v.Jobs))
}

func writeTestNotification(w io.Writer, v testNotificationView) {
	_, _ = fmt.Fprintf(w, "Sent a test alert (Slack answered %d).\n", v.SlackStatus)
}
