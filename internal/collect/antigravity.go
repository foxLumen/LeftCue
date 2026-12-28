package collect

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	_ "modernc.org/sqlite"
)

var (
	antiFile   = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}\.db$`)
	antiModel  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)
	antiEffort = regexp.MustCompile(`(?i)\((minimal|low|medium|high|xhigh|max)\)$`)
)

func Antigravity(home string) []Source {
	var sources []Source
	for _, profile := range []struct{ agent, folder string }{
		{"Antigravity", "antigravity"},
		{"Antigravity CLI", "antigravity-cli"},
	} {
		source := Source{Agent: profile.agent, Parse: parseAntigravity, Incremental: resumeAntigravity}
		if dir := sessionDir(home, ".gemini", profile.folder, "conversations"); dir != "" {
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if e.Type().IsRegular() && antiFile.MatchString(e.Name()) {
					source.Files = append(source.Files, filepath.Join(dir, e.Name()))
				}
			}
		}
		sources = append(sources, source)
	}
	return sources
}

// Field numbers follow the installed Cortex protobuf descriptors. Tool
// receipts are inspected separately and never added to the checkpoint.
type antiMessage []byte

func (m antiMessage) field(number protowire.Number, kind protowire.Type) antiMessage {
	for len(m) != 0 {
		num, typ, n := protowire.ConsumeTag(m)
		if n < 0 {
			break
		}
		m = m[n:]
		length := protowire.ConsumeFieldValue(num, typ, m)
		if length < 0 {
			break
		}
		if num == number && typ == kind {
			return m[:length]
		}
		m = m[length:]
	}
	return nil
}

func (m antiMessage) bytes(number protowire.Number) antiMessage {
	v, _ := protowire.ConsumeBytes(m.field(number, protowire.BytesType))
	return v
}

func (m antiMessage) integer(number protowire.Number) int64 {
	v, _ := protowire.ConsumeVarint(m.field(number, protowire.VarintType))
	return int64(v)
}

func (m antiMessage) tokenCounter(number protowire.Number) (int64, bool) {
	v, n := protowire.ConsumeVarint(m.field(number, protowire.VarintType))
	return int64(v), n > 0 && int64(v) >= 0
}

func (m antiMessage) tokenBuckets(e *Event) {
	// Proto3 often omits zero values. The wire cannot distinguish such an
	// omission from a provider that never reported this kind of cache usage.
	e.PlainInput, e.PlainKnown = m.tokenCounter(2)
	read, readKnown := m.tokenCounter(5)
	write, writeKnown := m.tokenCounter(4)
	e.ReadKnown, e.WriteKnown = readKnown, writeKnown
	addTokenBuckets(e, e.PlainInput, read, write, m.integer(3), 0)
	// ModelUsageStats.output_tokens includes both thinking (9) and response
	// tokens (10). There is no independent total in the metadata.
	if thinking := m.integer(9); thinking > 0 && thinking <= e.Output {
		e.Reasoning = thinking
	}
}

// The desktop client uses workspace_uris[0] for an existing conversation.
// Only fall back to workspaces[0].workspace_folder_absolute_uri when field 7
// is absent. An invalid first root must not promote an additional folder.
func (m antiMessage) directory() string {
	var legacy antiMessage
	for len(m) > 0 {
		num, typ, n := protowire.ConsumeField(m)
		if n < 0 {
			return ""
		}
		if num == 7 {
			if typ != protowire.BytesType {
				return ""
			}
			return antiWorkspacePath(m.bytes(7))
		}
		if num == 1 && legacy == nil {
			legacy = m[:n]
		}
		m = m[n:]
	}
	return antiWorkspacePath(legacy.bytes(1).bytes(1))
}

func antiWorkspacePath(uri antiMessage) string {
	u, err := url.Parse(string(uri))
	if err != nil || u.Scheme != "file" || u.Host != "" || u.User != nil ||
		!filepath.IsAbs(u.Path) || strings.HasPrefix(u.Path, "//") ||
		!utf8.ValidString(u.Path) || strings.ContainsAny(u.Path, "\x00\r\n") {
		return ""
	}
	return u.Path
}

// The conversation database has no reliable "last changed step" column.
// Fingerprint just the two metadata projections. Reuse decoded steps by
// index and generators by content, including after a restart. This also
// catches edits to earlier steps and late model attribution.
type antiGeneration struct {
	ID, Model, Effort string
	SingleStep        bool
}

type antiStep struct {
	Digest string
	Kind   int64
	Event  Event
}

type antiState struct {
	Conversation string
	Generators   map[string]antiGeneration
	Steps        map[int64]antiStep
}

func antiDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func antiGenerations(db *sql.DB, prev, next *antiState) (map[string]antiGeneration, error) {
	rows, err := db.Query("SELECT data FROM gen_metadata")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]antiGeneration)
	for rows.Next() {
		var raw sql.RawBytes
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		digest := antiDigest(raw)
		if g, ok := prev.Generators[digest]; ok {
			next.Generators[digest], out[g.ID] = g, g
			continue
		}
		generator := antiMessage(raw)
		chat := generator.bytes(1)
		id := chat.bytes(4).bytes(7)
		if len(id) == 0 {
			continue
		}
		g := antiGeneration{ID: Hash("antigravity-generation", string(id))}
		if name := chat.bytes(19); antiModel.Match(name) {
			g.Model = string(name)
		}
		if match := antiEffort.FindSubmatch(chat.bytes(21)); match != nil {
			g.Effort = strings.ToLower(string(match[1]))
		}
		// Packed step_indices. Tool generations also produce tool steps.
		steps := generator.bytes(2)
		_, n := protowire.ConsumeVarint(steps)
		g.SingleStep = n > 0 && n == len(steps)
		next.Generators[digest], out[g.ID] = g, g
	}
	return out, rows.Err()
}

func parseAntigravity(path string, _ io.Reader, emit func(Event), _ func(Quota)) error {
	return resumeAntigravity(path, nil, nil, emit, nil)
}

func resumeAntigravity(path string, _ io.Reader, c *Checkpoint, emit func(Event), _ func(Quota)) error {
	var prev antiState
	if err := c.restore(&prev); err != nil {
		return err
	}
	// Immutable reads only the checkpointed database, never acquiring locks,
	// creating sidecars or opening an agent's live WAL.
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var cascade string
	var source int
	if err := db.QueryRow("SELECT cascade_id, source FROM trajectory_meta LIMIT 1").Scan(&cascade, &source); err != nil {
		return err
	}
	var metadata []byte
	if err := db.QueryRow("SELECT data FROM trajectory_metadata_blob LIMIT 1").Scan(&metadata); err != nil {
		return err
	}
	// The user confirmed this subscription. ModelUsageStats.api_provider
	// describes the upstream inference service, not the user's billing plan.
	base := Event{Agent: "Antigravity", Provider: "Google 订阅", Dir: antiMessage(metadata).directory()}
	if source == 17 { // CORTEX_TRAJECTORY_SOURCE_CLI
		base.Agent = "Antigravity CLI"
	}
	base.NormalizeAgent()
	next := antiState{Conversation: Hash(cascade), Steps: map[int64]antiStep{}, Generators: map[string]antiGeneration{}}
	if next.Conversation != prev.Conversation {
		prev = antiState{}
	}
	models, err := antiGenerations(db, &prev, &next)
	if err != nil {
		return err
	}
	rows, err := db.Query("SELECT idx, step_type, status, metadata FROM steps WHERE step_type IN (14,15) ORDER BY idx")
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending pendingQuestions
	for rows.Next() {
		var index, kind, status int64
		var data sql.RawBytes
		if err := rows.Scan(&index, &kind, &status, &data); err != nil {
			return err
		}
		digest := antiDigest(data)
		step, ok := prev.Steps[index]
		if !ok || step.Digest != digest || step.Kind != kind {
			step = antiStep{digest, kind, decodeAntiStep(antiMessage(data), cascade, index, kind)}
		}
		next.Steps[index] = step
		e := step.Event
		if e.ID == "" {
			continue
		}
		e.Dir, e.Provider = base.Dir, base.Provider
		e.Agent, e.SourceAgent = base.Agent, base.SourceAgent
		if kind == 14 {
			pending = append(pending, e)
			continue
		}
		generation := models[e.ID]
		e.Model, e.Effort = generation.Model, generation.Effort
		pending.flush(e, emit)
		if generation.SingleStep && status == 3 && e.Output > 0 {
			e.Replies = 1
		}
		if e.Input+e.Output > 0 {
			emit(e)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	pending.flush(Event{}, emit)
	if err := antiExecReceipts(db, base.Dir, emit); err != nil {
		return err
	}
	return c.save(next)
}

func decodeAntiStep(step antiMessage, session string, index int64, kind int64) Event {
	e := Event{At: step.bytes(1).integer(1)}
	if e.At <= 0 {
		return Event{}
	}
	// Forks repeat earlier messages. Keep their original identities.
	origin := step.bytes(20)
	if id := origin.bytes(4); len(id) > 0 {
		session, index = string(id), origin.integer(2)
	}
	e.Session = Hash("antigravity", session)
	if kind == 14 {
		if step.integer(3) == 4 {
			e.ID = Hash("antigravity-user", e.Session, strconv.FormatInt(index, 10))
			e.Users = 1
		}
		return e
	}
	usage := step.bytes(9)
	if id := usage.bytes(7); len(id) > 0 {
		e.ID = Hash("antigravity-generation", string(id))
		usage.tokenBuckets(&e)
	}
	return e
}
