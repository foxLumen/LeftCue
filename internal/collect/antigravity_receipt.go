package collect

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Older conversation files have no step_payload column. Prefilter on the
// small metadata blob before loading any potentially large tool output.
func antiExecReceipts(db *sql.DB, dir string, emit func(Event)) error {
	var available bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('steps') WHERE name='step_payload')").Scan(&available); err != nil || !available {
		return err
	}
	rows, err := db.Query(`SELECT step_payload FROM steps WHERE step_type=132 AND status=3
		AND instr(metadata,'--ephemeral')>0 ORDER BY idx`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var payload sql.RawBytes
		if err := rows.Scan(&payload); err != nil {
			return err
		}
		if e := antiExecReceipt(antiMessage(payload)); e.ID != "" {
			e.Dir = dir
			emit(e)
		}
	}
	return rows.Err()
}

// Accept literal argv only. A quoted example in a prompt, a shell expansion
// or the exit code of a subsequent command cannot establish an invocation.
const antiExecWord = `(?:'[^']*'|"[^"\\$\x60]*"|[a-zA-Z0-9_./~+=:@,-]+)`

var (
	antiExecPrefix = regexp.MustCompile(`^(?:mkdir[ \t]+-p[ \t]+` + antiExecWord + `[ \t]+&&[ \t]+)?codex[ \t]+exec[ \t]+`)
	antiExecArg    = regexp.MustCompile(`^(` + antiExecWord + `)(?:[ \t]+|$)`)
	antiExecHeader = regexp.MustCompile(`(?m)^OpenAI Codex v[0-9]+\.[0-9]+\.[0-9]+[-a-zA-Z0-9.]*\n--------\nworkdir: [^\n]+\nmodel: +(\S+)\nprovider: [^\n]+\n(?:[a-z ]+: [^\n]+\n){0,12}session id: ([a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12})\n--------\nuser\n`)
	antiExecFooter = regexp.MustCompile(`(?:^|\n)tokens used\r?\n([1-9][0-9]*|[1-9][0-9]{0,2}(?:,[0-9]{3})+)\r?\n?$`)
)

func antiExecCommand(cmd string) (string, bool, bool) {
	cmd = strings.TrimSpace(cmd)
	prefix := antiExecPrefix.FindString(cmd)
	if prefix == "" {
		return "", false, false
	}
	cmd = cmd[len(prefix):]
	next := func() string {
		m := antiExecArg.FindStringSubmatch(cmd)
		if m == nil {
			return ""
		}
		cmd = cmd[len(m[0]):]
		if arg := m[1]; arg[0] == '\'' || arg[0] == '"' {
			return arg[1 : len(arg)-1]
		}
		return m[1]
	}
	var model string
	var ephemeral, structured bool
	for cmd != "" {
		switch arg := next(); arg {
		case "--ephemeral":
			ephemeral = true
		case "--json", "--experimental-json":
			structured = true
		case "-m", "--model":
			if model != "" {
				return "", false, false
			}
			model = next()
			if !antiModel.MatchString(model) {
				return "", false, false
			}
		case "-C", "--cd", "-o", "--output-last-message", "-s", "--sandbox", "-c", "--config":
			if next() == "" {
				return "", false, false
			}
		case "--skip-git-repo-check":
		default:
			return model, structured, ephemeral && arg != "" && arg != "resume" && arg != "review" && !strings.HasPrefix(arg, "-") && cmd == ""
		}
	}
	return "", false, false
}

func antiExecReceipt(payload antiMessage) Event {
	meta := payload.bytes(5)
	start, end := meta.bytes(32).integer(1), meta.bytes(8).integer(1)
	if payload.integer(1) != 132 || payload.integer(4) != 3 || start <= 0 || end < start {
		return Event{}
	}
	body := payload.bytes(140).bytes(2)
	run := body.bytes(3).bytes(10).bytes(3)
	if exit, ok := run.tokenCounter(3); !ok || exit != 0 {
		return Event{}
	}
	var args struct{ CommandLine string }
	if json.Unmarshal(meta.bytes(4).bytes(3), &args) != nil || args.CommandLine != string(run.bytes(1)) {
		return Event{}
	}
	model, structured, ok := antiExecCommand(args.CommandLine)
	if !ok {
		return Event{}
	}
	var e Event
	if structured {
		e = antiExecJSON(run.bytes(4), args.CommandLine, model)
	} else {
		e = antiExecText(body.bytes(1), run.bytes(4), args.CommandLine, model)
	}
	if e.ID == "" {
		return Event{}
	}
	e.Agent, e.SourceAgent, e.Caller, e.Provider = "Codex", "Codex CLI", "Antigravity", "未识别"
	e.InvocationStart, e.At = start, end
	return e
}

// Codex exec emits one JSON object per line. Only accept an intact stream
// for one new thread and one completed turn. Never repair it with text.
func antiExecJSON(raw []byte, command, model string) Event {
	var session string
	var started bool
	var e Event
	for line := range bytes.Lines(raw) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var event struct {
			Type   string
			Thread string `json:"thread_id"`
			Item   struct{ ID, Type string }
			Usage  map[string]codexCount
		}
		if e.ID != "" || json.Unmarshal(line, &event) != nil {
			return Event{}
		}
		switch event.Type {
		case "thread.started":
			if session != "" || !callerUUID.MatchString(event.Thread) || strings.Contains(command, event.Thread) {
				return Event{}
			}
			session = event.Thread
		case "turn.started":
			if session == "" || started {
				return Event{}
			}
			started = true
		case "item.started", "item.updated", "item.completed":
			if !started || event.Item.ID == "" || event.Item.Type == "" || event.Item.Type == "error" {
				return Event{}
			}
		case "turn.completed":
			u := event.Usage
			input, output, read := u["input_tokens"], u["output_tokens"], u["cached_input_tokens"]
			write, reason, total := u["cache_write_input_tokens"], u["reasoning_output_tokens"], u["total_tokens"]
			for _, counter := range u {
				if !counter.known {
					return Event{}
				}
			}
			if !started || !input.known || !output.known || !read.known || input.n+output.n <= 0 ||
				read.n > input.n || write.n > input.n-read.n || reason.n > output.n ||
				(total.known && total.n != input.n+output.n) {
				return Event{}
			}
			e = Event{ID: Hash("codex-exec-receipt", session), Session: Hash("codex", session), Model: model,
				Input: input.n, Output: output.n, Cached: read.n, ReadKnown: true, CacheWrite: write.n,
				WriteKnown: write.known, Reasoning: reason.n, RawTotal: total.n}
		default:
			return Event{}
		}
	}
	return e
}

func antiExecText(formattedOutput, rawOutput []byte, command, model string) Event {
	// The terminal snapshot can omit the beginning, while the formatted
	// result retains the header and tail. Both must end in the same receipt.
	report := bytes.ReplaceAll(formattedOutput, []byte("\r\n"), []byte("\n"))
	header := antiExecHeader.FindSubmatch(report)
	if header == nil || !antiModel.Match(header[1]) || (model != "" && model != string(header[1])) ||
		bytes.Count(report, []byte("OpenAI Codex v")) != 1 || bytes.Count(report, []byte("\nsession id: ")) != 1 {
		return Event{}
	}
	// A fresh session ID cannot already be present in the input prompt.
	session := string(header[2])
	_, transcript, _ := bytes.Cut(report, header[0])
	if strings.Contains(command, session) || !bytes.Contains(transcript, []byte("\ncodex\n")) {
		return Event{}
	}
	formatted, raw := antiExecFooter.FindSubmatch(report), antiExecFooter.FindSubmatch(rawOutput)
	if formatted == nil || raw == nil || !bytes.Equal(formatted[1], raw[1]) {
		return Event{}
	}
	total, err := strconv.ParseInt(strings.ReplaceAll(string(raw[1]), ",", ""), 10, 64)
	if err != nil {
		return Event{}
	}
	return Event{ID: Hash("codex-exec-receipt", session), Session: Hash("codex", session),
		Model: string(header[1]), Unsplit: total}
}
