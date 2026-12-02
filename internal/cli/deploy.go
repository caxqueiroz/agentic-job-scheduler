package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

const deployUsage = `usage: ajs deploy MODULE --code-ref REF [--job NAME] [--python CMD] [--paused [--pause-note TEXT]] [--api URL] [--json]
  Build the spec of the job in MODULE with the Python SDK
  (CMD -m ajs.cli spec MODULE) and upload it as a new job version.
  The ajs command line never imports job code itself.

  --code-ref    container image or package version holding the job code
                (default $AJS_CODE_REF; required)
  --job         the job to deploy, when MODULE defines several
  --python      the Python command, split on spaces (default $AJS_PYTHON or
                python3), for example "uv run python"
  --paused      leave the job's schedule paused: it starts no run until
                it is resumed (ignored when the job has no schedule)
  --pause-note  why it is paused, shown with the schedule (needs --paused)
`

// maxSpecBytes bounds the spec read from the SDK.
const maxSpecBytes = 8 << 20

func deployCmd(ctx context.Context, c *cmdEnv, args []string) int {
	fs := c.flags(deployUsage)
	codeRef := fs.String("code-ref", "", "code reference")
	job := fs.String("job", "", "job name")
	python := fs.String("python", "", "Python command")
	paused := fs.Bool("paused", false, "leave the schedule paused")
	pauseNote := fs.String("pause-note", "", "why the schedule is paused")
	pos, ok := c.parse(fs, args, 1)
	if !ok {
		return c.parseExit
	}
	module := pos[0]
	if strings.HasPrefix(module, "-") {
		return c.usageError("invalid module %q", module)
	}
	if *pauseNote != "" && !*paused {
		return c.usageError("--pause-note needs --paused")
	}
	if *codeRef == "" {
		*codeRef = c.env.Getenv("AJS_CODE_REF")
	}
	if strings.TrimSpace(*codeRef) == "" {
		return c.usageError("--code-ref or AJS_CODE_REF is required: the image or package version holding the job code")
	}
	py := *python
	if py == "" {
		py = c.env.Getenv("AJS_PYTHON")
	}
	if py == "" {
		py = "python3"
	}
	pyCmd := strings.Fields(py)
	if len(pyCmd) == 0 {
		return c.usageError("--python must name a command")
	}
	cl, err := c.connect()
	if err != nil {
		return c.fail(err)
	}
	spec, name, err := buildSpec(ctx, c.env, pyCmd, module, *job, c.stderr)
	if err != nil {
		return c.fail(err)
	}
	resp, err := cl.jobs.DeployJobVersion(ctx, connect.NewRequest(&ajsv1.DeployJobVersionRequest{
		JobName: name, Spec: spec, CodeRef: *codeRef, PauseSchedule: *paused, PauseNote: *pauseNote,
	}))
	if err != nil {
		return c.fail(err)
	}
	view := deployFromProto(resp.Msg.GetVersion(), resp.Msg.GetSchedule())
	if c.json {
		c.printJSON(view)
	} else {
		writeDeploy(c.stdout, view)
	}
	return exitOK
}

// buildSpec runs the Python SDK and returns the spec and the job name in it.
func buildSpec(ctx context.Context, env Env, python []string, module, job string, stderr io.Writer) (*structpb.Struct, string, error) {
	args := make([]string, 0, len(python)+5)
	args = append(args, python[1:]...)
	args = append(args, "-m", "ajs.cli", "spec", module)
	if job != "" {
		args = append(args, "--job", job)
	}
	out, err := env.Exec(ctx, python[0], args, stderr)
	if err != nil {
		return nil, "", &cliError{code: "failed_precondition", message: fmt.Sprintf("the Python SDK could not build the spec of %s: %v", module, err), exit: exitFail}
	}
	if len(out) > maxSpecBytes {
		return nil, "", &cliError{code: "invalid_argument", message: "the spec is larger than 8 MiB", exit: exitFail}
	}
	var spec structpb.Struct
	if err := protojson.Unmarshal(bytes.TrimSpace(out), &spec); err != nil {
		return nil, "", &cliError{code: "invalid_argument", message: fmt.Sprintf("the Python SDK printed something that is not a JSON object: %v", err), exit: exitFail}
	}
	name := spec.GetFields()["name"].GetStringValue()
	if name == "" {
		return nil, "", &cliError{code: "invalid_argument", message: "the spec has no job name", exit: exitFail}
	}
	if job != "" && name != job {
		return nil, "", &cliError{code: "invalid_argument", message: fmt.Sprintf("asked for job %q, the SDK built %q", job, name), exit: exitFail}
	}
	return &spec, name, nil
}

// execCommand runs name with args. The child does not get $AJS_TOKEN: job
// modules run import-time code, and it has no use for the token.
func execCommand(ctx context.Context, name string, args []string, stderr io.Writer) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stderr = stderr
	cmd.Stdin = nil
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AJS_TOKEN=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: maxSpecBytes + 1}
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("run %s: %w", name, err)
	}
	return out.Bytes(), nil
}

// limitedWriter keeps at most n bytes and drops the rest.
type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil
	}
	k := min(len(p), l.n)
	if _, err := l.w.Write(p[:k]); err != nil {
		return 0, err
	}
	l.n -= k
	return len(p), nil
}
