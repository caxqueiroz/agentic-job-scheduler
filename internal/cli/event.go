package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const eventUsage = `usage: ajs event <command> [flags]

commands:
  send JOB NAME [--body JSON | --body-file PATH]
                    send an event to the runs of JOB that wait for NAME

Every command takes --api URL and --json.
`

const eventSendUsage = `usage: ajs event send JOB NAME [--body JSON | --body-file PATH] [--api URL] [--json]
  Send the event NAME to JOB: it is stored, and every run of JOB that waits
  for it gets it. Needs scope run.

  NAME     a lowercase letter, then lowercase letters, digits or
           underscores; at most 63 characters
  --body       the event body: any JSON value of at most 64 KiB
  --body-file  read the body from a file
  Without a body flag the body is null.
`

// eventSendView is the result of ajs event send.
type eventSendView struct {
	EventID     string   `json:"event_id"`
	DeliveredTo []string `json:"delivered_to"`
}

func eventSendFromProto(r *ajsv1.SendEventResponse) eventSendView {
	out := eventSendView{EventID: r.GetEventId(), DeliveredTo: []string{}}
	out.DeliveredTo = append(out.DeliveredTo, r.GetDeliveredTo()...)
	return out
}

// eventCmd runs ajs event <command>.
func eventCmd(ctx context.Context, c *cmdEnv, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		w, code := c.stderr, exitUsage
		if len(args) > 0 {
			w, code = c.stdout, exitOK
		}
		_, _ = fmt.Fprint(w, eventUsage)
		return code
	}
	if args[0] != "send" {
		c.usageText = eventUsage
		return c.usageFailure(fmt.Sprintf("unknown event command %q", args[0]))
	}
	c.name = "event send"
	return eventSend(ctx, c, args[1:])
}

func eventSend(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(eventSendUsage)
	body := fs.String("body", "", "event body, a JSON value")
	bodyFile := fs.String("body-file", "", "file holding the event body")
	bodySet, fileSet := false, false
	pos, ok := c.parse(fs, args, 2)
	if !ok {
		return c.parseExit
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "body":
			bodySet = true
		case "body-file":
			fileSet = true
		}
	})
	if bodySet && fileSet {
		return c.usageError("use --body or --body-file, not both")
	}
	value, err := parseEventBody(*body, bodySet, *bodyFile, fileSet)
	if err != nil {
		return c.fail(err)
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.runs.SendEvent(ctx, connect.NewRequest(&ajsv1.SendEventRequest{JobName: pos[0], Name: pos[1], Body: value}))
	if err != nil {
		return c.fail(err)
	}
	v := eventSendFromProto(resp.Msg)
	if c.json {
		c.printJSON(v)
	} else {
		writeEventSend(c.stdout, v)
	}
	return exitOK
}

// parseEventBody reads the body from --body or --body-file; nil is null.
func parseEventBody(body string, bodySet bool, file string, fileSet bool) (*structpb.Value, error) {
	var data []byte
	switch {
	case bodySet:
		data = []byte(body)
	case fileSet:
		f, err := os.Open(file)
		if err != nil {
			return nil, usageErr("--body-file: %v", err)
		}
		defer func() { _ = f.Close() }()
		data, err = io.ReadAll(io.LimitReader(f, maxEventFileBytes+1))
		if err != nil {
			return nil, usageErr("--body-file: %v", err)
		}
	default:
		return nil, nil
	}
	if len(data) > maxEventFileBytes {
		return nil, usageErr("the event body file is larger than 1 MiB")
	}
	var v structpb.Value
	if err := protojson.Unmarshal(data, &v); err != nil {
		flagName := "--body"
		if fileSet && !bodySet {
			flagName = "--body-file"
		}
		return nil, usageErr("%s is not valid JSON", flagName)
	}
	var compact bytes.Buffer
	enc := json.NewEncoder(&compact)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v.AsInterface()); err != nil {
		return nil, usageErr("the event body cannot be encoded: %v", err)
	}
	if compact.Len()-1 > maxEventBodyBytes { // minus the newline Encode adds
		return nil, usageErr("the event body is larger than 64 KiB")
	}
	return &v, nil
}

// maxEventBodyBytes is the API's limit on an event body (compact JSON).
const maxEventBodyBytes = 64 * 1024

// maxEventFileBytes bounds what --body-file reads, before the compact size
// is measured.
const maxEventFileBytes = 1 << 20

func writeEventSend(w io.Writer, v eventSendView) {
	_, _ = fmt.Fprintf(w, "Event:      %s\n", v.EventID)
	switch n := len(v.DeliveredTo); n {
	case 0:
		_, _ = fmt.Fprintln(w, "Delivered:  no run is waiting for it; it will count for waits that accept it (accept_since)")
	case 1:
		_, _ = fmt.Fprintf(w, "Delivered:  1 run: %s\n", v.DeliveredTo[0])
	default:
		_, _ = fmt.Fprintf(w, "Delivered:  %d runs: %s\n", n, strings.Join(v.DeliveredTo, ", "))
	}
}
