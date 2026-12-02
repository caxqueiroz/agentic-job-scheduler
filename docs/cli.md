# The `ajs` command line

`ajs` is the command line for people and CI. It talks to the Connect-RPC API
(see [api.md](api.md)) with an API token. `ajs help` and `ajs <command> -h`
list every flag.

## Sign in

```bash
ajs login --api https://ajs.example            # type or paste the token; it is not echoed
printenv CI_AJS_TOKEN | ajs login --api https://ajs.example   # CI
ajs logout
```

`ajs login` reads the token from stdin, never from a flag, so it stays out
of shell history. It checks the token with `AuthService.WhoAmI`, then
stores the token and API URL in `credentials.json` (mode 0600, in a 0700
directory) under `$AJS_CONFIG_DIR`, or `<user config dir>/ajs`
(`~/.config/ajs` on Linux, `~/Library/Application Support/ajs` on macOS).
`ajs` refuses a credentials file that others can read. The OS keychain is
not used in this version.

`$AJS_TOKEN` takes precedence over the stored token. The API URL comes from
`--api`, `$AJS_API_URL`, the stored login, or `http://localhost:8080`.

## Commands

| Command | What it does | Scope |
|---------|--------------|-------|
| `ajs deploy MODULE --code-ref REF [--job NAME] [--python CMD] [--paused [--pause-note TEXT]]` | Builds the spec with the Python SDK (`CMD -m ajs.cli spec MODULE`) and uploads it with its code reference; `--paused` leaves the job's schedule paused | admin |
| `ajs run JOB [--version N] [--input FILE\|JSON\|-] [--wait] [--poll D] [--timeout D]` | Starts a run; `--wait` follows it until it ends | run (and read for `--wait`) |
| `ajs runs [--job NAME] [--status S,...] [--late] [--limit N] [--page-token T]` | Lists runs, newest first; `--late` only those past their job's `late_after` | read |
| `ajs status RUN` | Shows a run, every task attempt, and the run's token use and cost | read |
| `ajs logs RUN [--task ID] [--item N] [--attempt N] [--follow]` | Prints task logs; `--follow` keeps going until the run ends | read |
| `ajs cancel RUN` | Asks the scheduler to cancel a run | run |
| `ajs retry RUN [--from TASK] [--wait] [--poll D] [--timeout D]` | Starts a new run that retries a failed or cancelled run; `--from` reuses the tasks that succeeded upstream of TASK | run (and read for `--wait`) |
| `ajs approve RUN TASK [--comment TEXT]` | Approves a waiting approval step and prints who decided | approve (and read for the outcome) |
| `ajs reject RUN TASK --reason TEXT` | Rejects a waiting approval step and prints who decided | approve (and read for the outcome) |
| `ajs event send JOB NAME [--body JSON \| --body-file PATH]` | Sends an event to the runs of JOB that wait for NAME and prints the event ID and the runs it reached. With no run waiting it says so: the event is stored and counts for waits that accept it (`accept_since`). Without a body flag the body is `null`; a body is any JSON value of at most 64 KiB | run |
| `ajs explain RUN` | Explains why a run failed (same answer as the MCP tool `explain_failure`) | read |
| `ajs calendar list`, `ajs calendar show NAME [--year YYYY]` | Lists business calendars; shows one with its holidays | read |
| `ajs calendar create NAME [--weekend sat,sun]`, `set-weekend NAME --weekend D,D`, `delete NAME` | Creates a calendar, changes its weekend days, deletes it | admin |
| `ajs calendar holidays set NAME (--file PATH \| --clear) (--year YYYY \| --from DATE --to DATE) [--through DATE]` | Replaces the holidays of a year or date range | admin |

`ajs deploy` runs the Python SDK as a subprocess; `ajs` never imports job
code. The subprocess does not get `$AJS_TOKEN`. `--code-ref` defaults to
`$AJS_CODE_REF` and `--python` to `$AJS_PYTHON` or `python3`; it is split
on spaces, for example `--python "uv run python"`. With `--paused`, the
job's schedule is created paused, or paused if it exists, so it starts no
run until `ScheduleService/ResumeSchedule`; `--pause-note` says why. A job
without a schedule ignores it. The output shows the schedule after the
deploy, when there is one.

When the job has a schedule, `ajs deploy` also prints its rule, the next
three run times (in the schedule's time zone) and, when the calendar's
holiday list is about to run out, a warning:

```text
Schedule: 1st business day of the month at 10:00 (America/Sao_Paulo, calendar br)
Next:     2026-12-01T10:00:00-03:00, 2027-01-04T10:00:00-03:00, 2027-02-01T10:00:00-03:00
Warning:  calendar br has holidays only through 2026-12-31; runs after that ignore holidays
```

`--input` takes an inline JSON object (`--input '{"topic":"x"}'`), a file
holding one, or `-` for stdin.

`ajs status` lists a run's event waits, with `waiting for event NAME since
10:00, times out at 20:00` while one waits.

`ajs approve` and `ajs reject` send the decision, then read the run (for
up to 30 seconds) until the approval shows an outcome. The run applies the
first decision it gets, so:

- exit 0 with `applied: true`: this decision was applied; the output names
  who decided (the token's name and id), when, and the comment;
- exit 1 with error `decision_lost`: another decision was applied first
  (even one from the same token), or the approval timed out or the run
  stopped waiting; the output says which and who decided;
- exit 0 with `status: submitted`: the decision was sent but its outcome is
  not known yet: the run had not applied it before the wait ended, or the
  token lacks scope `read`. Run the same command again later: once the
  approval is decided it is refused (`failed_precondition`), naming who
  decided when the token holds `read`.

`--reason` is recorded as the rejection's comment. Comments are never
logged.

`ajs explain` classifies each failed task's error (timeout, rate_limit,
tool_error, model_refusal, invalid_output, code_exception or cancelled),
redacts secrets and lists suggested next steps. The UI's failure view and
`RunService.ExplainFailure` add the path, logs and inputs.

`ajs retry` starts a new run of the same job version with the same inputs
and prints its ID. Without `--from` the whole job runs again. With `--from
TASK` (a task id from `ajs explain` or `ajs status`) the tasks that
succeeded upstream of it keep their outputs and only TASK and what follows
run again; this needs the failed run's history in Temporal, and once that
is gone the API refuses it (`failed_precondition`), while a retry without
`--from` still works. The new run shows `Retry of:` in `ajs status` and
`retry_of_run_id` (and `retry_from_task_id`) with `--json`. A run that
has not failed or been cancelled cannot be retried (exit 1).

`ajs status` (and `ajs run --wait`) shows each attempt and, with `--json`,
its `outputs`, `model` and `usage`, plus `reused_from_run_id` for a task a
retry reused instead of running it. The run's total `usage` covers every
attempt, failed ones included: `input_tokens`, `output_tokens`, `cost_pusd`
(pico-USD, exact), `cost_usd` and `cost_complete` (false when a model had no
price). The text output prints the total on a `Usage:` line and marks
reused tasks.

A run that went past its job's `late_after` shows `running (late by 40 min)`
in `ajs runs` and a `Late by:  40 min` line in `ajs status`; with `--json`,
`late_by` holds the same text.

### Calendars

A business calendar is weekend days plus the holidays your team enters
(see [Calendars](api.md#calendars)). The yearly update is one command:

```bash
ajs calendar create br                       # weekend: Sat, Sun
ajs calendar holidays set br --file 2027.csv --year 2027
ajs calendar show br --year 2027
```

`2027.csv` has one `date,name` line per holiday; a header row, a byte order
mark, Windows line ends and empty trailing columns (as spreadsheets export)
are fine, and names with
commas are quoted:

```csv
date,name
2027-01-01,Synthetic New Year
2027-12-24,"Synthetic Winter Day, observed"
```

A file ending in `.json` is read as `[{"date": "2027-01-01", "name": "..."}]`
instead. `holidays set` replaces only the holidays inside the year (or
`--from`..`--to`), so running it again with the same file changes nothing,
and marks the list complete through the end of the range (never earlier than
the calendar's current date, so fixing a past year keeps later years
covered) unless `--through` says otherwise. A bad line is reported by its
number before anything is sent. A file with no holidays is refused, so a
wrong file can't wipe a year; to remove a range's holidays on purpose, pass
`--clear` instead of `--file`.

### Slack alerts

`ajs notifications` manages the namespace's Slack alerts (scope `admin`; the
API needs `AJS_SECRET_KEY`, see [deploying.md](deploying.md#slack-alerts)).

```bash
ajs notifications slack set --url-file hook.txt     # all three alerts, every job
ajs notifications slack set --events run_failed --jobs nightly,weekly < hook.txt
ajs notifications show
ajs notifications test
ajs notifications slack delete
```

The webhook URL (`https://hooks.slack.com/services/...`) is the first line of
`--url-file` or of stdin, never an argument, so it stays out of shell history
and process lists; a positional argument is a usage error. On a terminal,
`ajs` asks `Paste the Slack webhook URL, then press Enter:` and does not echo
what you type. The URL is never printed back.

`--events` takes `run_late`, `run_failed` and `calendar_coverage_ending`,
comma-separated (default: all three); `--jobs` limits the run alerts to
those jobs (default: every job; calendar alerts ignore it). `slack set`
replaces the earlier settings and prints them like `show`:

```
Slack: set (hooks.slack.com)
Events: run_failed
Jobs: nightly, weekly
```

`Events:` and `Jobs:` list the choices, or say `all`. Without a webhook,
`show` prints `Slack: not set`. `test` posts a test alert and prints `Sent a
test alert (Slack answered 200).`; it fails if no webhook is set or Slack
refuses (`slack answered HTTP 404`). `slack delete` also drops alerts not yet
sent; with nothing set it prints `Slack: not set` and exits 0, since the
webhook is already gone. With `--json`, `show` and `slack set` print
`slack_set`, `slack_host`, `events`, `jobs` and `updated_at`.

## Output and exit codes

Output is for people by default. `--json` prints stable snake_case JSON for
scripts (`ajs logs --json` prints one JSON object per line). Errors go to
stderr; with `--json` they are `{"error":{"code":"...","message":"..."}}`.

| Exit code | Meaning |
|-----------|---------|
| 0 | Success; with `--wait`, the run succeeded |
| 1 | Failure, including a failed or cancelled run with `--wait`, or a wait stopped by `--timeout` or Ctrl-C (the run goes on) |
| 2 | Usage error |
| 3 | No token, a refused token, or a missing scope |

```bash
ajs run digest --input inputs.json --wait --json > result.json || ajs explain "$(jq -r .run.run_id result.json)"
```
