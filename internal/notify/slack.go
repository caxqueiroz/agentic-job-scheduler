package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	slackHost    = "hooks.slack.com"
	postTimeout  = 10 * time.Second
	errSlackURL  = "slack webhook URL must be https://hooks.slack.com/services/…"
	maxDrainBody = 4096
)

// CheckSlackURL checks that raw is a Slack incoming webhook URL (https, host
// hooks.slack.com, no port or userinfo, path under /services/) and returns
// its host. The error never contains the URL.
func CheckSlackURL(raw string) (host string, err error) {
	u, perr := url.Parse(raw)
	if perr != nil || u.Scheme != "https" || u.Hostname() != slackHost || u.Host != slackHost ||
		u.User != nil || !strings.HasPrefix(u.Path, "/services/") {
		return "", errors.New(errSlackURL)
	}
	return u.Hostname(), nil
}

// Slack posts messages to Slack incoming webhooks.
type Slack struct {
	// Client defaults to a client with a 10 s timeout.
	Client *http.Client
	// Override, when set, replaces the scheme and host of every webhook URL
	// (the path is kept). Tests point it at an httptest server.
	Override string
}

// Post sends text to webhookURL and returns the HTTP status. Any 2xx status
// is success; other statuses come back with a nil error and the caller
// decides. A transport failure returns status 0 and an error without the URL.
func (s Slack) Post(ctx context.Context, webhookURL, text string) (status int, err error) {
	target, err := s.target(webhookURL)
	if err != nil {
		return 0, err
	}
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return 0, fmt.Errorf("encode slack message: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("build slack request failed")
	}
	req.Header.Set("Content-Type", "application/json")

	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: postTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return 0, fmt.Errorf("post to slack: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrainBody))
	return resp.StatusCode, nil
}

func (s Slack) target(webhookURL string) (string, error) {
	if s.Override == "" {
		return webhookURL, nil
	}
	hook, err := url.Parse(webhookURL)
	if err != nil {
		return "", errors.New("invalid slack webhook URL")
	}
	over, err := url.Parse(s.Override)
	if err != nil {
		return "", errors.New("invalid slack override URL")
	}
	hook.Scheme, hook.Host = over.Scheme, over.Host
	return hook.String(), nil
}

// Permanent reports whether a Slack status means retrying cannot help.
func Permanent(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	}
	return false
}
