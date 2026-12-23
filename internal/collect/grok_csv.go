package collect

import (
	"bufio"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxGrokBytes       = 64 << 20
	maxGrokRows        = 250_000
	maxGrokRecordBytes = 64 << 10
	maxGrokColumns     = 64
)

var grokModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/#-]{0,159}$`)

type grokColumns struct {
	item, eventTime, product, usage, model int
}

func grokHeader(row []string) (grokColumns, error) {
	var h grokColumns
	cols := map[string]*int{
		"billing item id": &h.item, "event time": &h.eventTime,
		"product": &h.product, "usage": &h.usage, "model": &h.model,
	}
	found := map[string]bool{}
	for i, name := range row {
		name = strings.ToLower(strings.TrimSpace(name))
		dst, ok := cols[name]
		if !ok {
			continue
		}
		if found[name] {
			return h, errors.New("Grok CSV 含重复的用量列")
		}
		*dst = i
		found[name] = true
	}
	if len(found) != len(cols) {
		return h, errors.New("Grok CSV 需包含 Billing Item ID、Event Time、Product、Usage 和 Model")
	}
	return h, nil
}

// Grok billing-items reports a sparse map of disjoint usage meters. The
// export contains both absent meters and explicit "0" counters. Only an
// actual counter establishes cache coverage. There is no raw total meter.
func grokTokens(s string, e *Event) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &raw) != nil || raw == nil {
		return false
	}
	for key, value := range raw {
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		if !strings.HasSuffix(key, "-tokens") {
			continue
		}
		n, err := strconv.ParseUint(string(value), 10, 40)
		if err != nil {
			return false
		}
		switch key {
		case "prompt-text-tokens":
			e.Input += int64(n)
			e.PlainInput, e.PlainKnown = int64(n), true
		case "cache-write-text-tokens":
			e.Input += int64(n)
			e.CacheWrite, e.WriteKnown = int64(n), true
		case "cached-prompt-text-tokens":
			e.Input += int64(n)
			e.Cached, e.ReadKnown = int64(n), true
		case "completion-text-tokens":
			e.Output = int64(n)
		default:
			// An unknown bucket could overlap a known one. Don't silently
			// turn an unrecognized export into a partial total.
			if n > 0 {
				return false
			}
		}
	}
	return e.Input+e.Output <= 100_000_000_000
}

func (h grokColumns) event(row []string, n int, latest time.Time, accept func(int64) bool) (Event, error) {
	e := Event{Provider: "未识别"}
	var namespace string
	switch strings.TrimSpace(row[h.product]) {
	case "cursor":
		e.Agent, namespace = "Cursor", "cursor-request"
	case "grok-bot":
		e.Agent, namespace = "Grok Bot", "grok-request"
	default:
		return Event{}, nil
	}
	instant, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(row[h.eventTime]))
	if err != nil || instant.Unix() <= 0 || instant.After(latest) {
		return Event{}, fmt.Errorf("Grok CSV 第 %d 条记录需使用有效的带时区时间", n)
	}
	e.At = instant.Unix()
	if accept != nil && !accept(e.At) {
		return Event{}, nil
	}
	if !grokTokens(row[h.usage], &e) {
		return Event{}, fmt.Errorf("Grok CSV 第 %d 条记录的 Usage 格式或 Token 数量不受支持", n)
	}
	if e.Input+e.Output == 0 {
		return Event{}, nil
	}
	model := strings.TrimSpace(row[h.model])
	if !grokModelName.MatchString(model) || strings.Contains(model, "..") || strings.Contains(model, "://") {
		return Event{}, fmt.Errorf("Grok CSV 第 %d 条记录的模型名称无效", n)
	}
	e.Model = strings.Clone(model)
	id := row[h.item]
	if len(id) == 0 || len(id) > 512 || strings.TrimSpace(id) != id || !utf8.ValidString(id) || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return Event{}, fmt.Errorf("Grok CSV 第 %d 条记录缺少有效的计费条目标识", n)
	}
	// Match the previously imported anonymized Cursor files, without ever
	// retaining the original billing ID, account fields, or the CSV row.
	digest := sha256.Sum256([]byte("grok-usage:" + id))
	e.ID = Hash(namespace, hex.EncodeToString(digest[:]))
	return e, nil
}

// ParseGrokCSV streams original billing events. The caller must discard all
// emitted rows if this returns an error, and deduplicate by the stable event ID.
func ParseGrokCSV(r io.Reader, emit func(Event)) error {
	return ParseGrokWindow(r, nil, emit)
}

// ParseGrokWindow checks CSV structure and Event Time before reading Usage.
// A valid archive can contain no rows in the requested period.
func ParseGrokWindow(r io.Reader, include func(int64) bool, emit func(Event)) error {
	skipped := false
	accept := func(ts int64) bool {
		if include != nil && !include(ts) {
			skipped = true
			return false
		}
		return true
	}
	file := &io.LimitedReader{R: r, N: MaxGrokBytes + 1}
	// Bound memory before encoding/csv can allocate for an oversized field
	// or unbounded commas. Allow one buffer of read-ahead between records.
	record := &io.LimitedReader{R: file, N: maxGrokRecordBytes + 1}
	buf := bufio.NewReader(record)
	if p, _ := buf.Peek(3); string(p) == "\xef\xbb\xbf" {
		_, _ = buf.Discard(3)
	}
	reader := csv.NewReader(buf)
	reader.TrimLeadingSpace, reader.ReuseRecord = true, true
	var h grokColumns
	latest := time.Now().Add(24 * time.Hour)
	emitted := false
	for n := 1; ; n++ {
		record.N = maxGrokRecordBytes + int64(buf.Size()) + 1
		before := reader.InputOffset()
		row, err := reader.Read()
		if file.N == 0 {
			return errors.New("Grok CSV 文件不能超过 64 MiB")
		}
		if record.N == 0 || reader.InputOffset()-before > maxGrokRecordBytes || len(row) > maxGrokColumns {
			return fmt.Errorf("Grok CSV 第 %d 条记录过长或列数过多", n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("Grok CSV 第 %d 条记录格式或列数有误", n)
		}
		if n == 1 {
			h, err = grokHeader(row)
			if err != nil {
				return err
			}
			continue
		}
		if n > maxGrokRows+1 {
			return errors.New("Grok CSV 一次最多读取 250,000 条记录")
		}
		e, err := h.event(row, n, latest, accept)
		if err != nil {
			return err
		}
		if e.ID != "" {
			emit(e)
			emitted = true
		}
	}
	if !emitted && !skipped {
		return errors.New("Grok CSV 中没有可用的 Cursor 或 Grok Bot 用量")
	}
	return nil
}
