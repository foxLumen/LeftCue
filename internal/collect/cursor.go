package collect

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const MaxCursorBytes = 8 << 20

// Cursor's local desktop transcripts may only have context occupancy and
// placeholder zero counters. Read user-supplied usage records instead. The
// shared Pi adapter also emits genuine cursor-agent calls via cursorPiUsage.
func CursorImports(dir string) []Source {
	src := Source{Agent: "Cursor", Parse: ParseCursorCSV}
	if root := sessionDir(dir, "imports", "cursor"); root != "" {
		entries, _ := os.ReadDir(root)
		for _, f := range entries {
			if f.Type().IsRegular() && !strings.HasPrefix(f.Name(), ".") && strings.EqualFold(filepath.Ext(f.Name()), ".csv") {
				src.Files = append(src.Files, filepath.Join(root, f.Name()))
			}
		}
	}
	return []Source{src}
}

type cursorHeader map[string]int

func cursorColumns(row []string) (cursorHeader, error) {
	h := cursorHeader{}
	for i, name := range row {
		name = strings.ToLower(strings.Join(strings.Fields(name), " "))
		switch name {
		case "date", "timestamp":
			name = "date"
		case "cache read tokens":
			name = "cache read"
		case "cache write tokens":
			name = "cache write"
		case "model", "input tokens", "output tokens", "total tokens", "cache read", "cache write", "request id",
			"usage type", "product",
			"input (w/ cache write)", "input (w/o cache write)":
		default:
			// Cost, account identifiers and other unrelated columns are ignored.
			continue
		}
		if _, ok := h[name]; ok {
			return nil, errors.New("CSV 含重复的用量列")
		}
		h[name] = i
	}
	has := func(name string) bool { _, ok := h[name]; return ok }
	split, plain := has("input (w/ cache write)"), has("input (w/o cache write)")
	hasDetails := has("output tokens") && (has("input tokens") || split && plain)
	if !has("date") || !has("model") || (!has("total tokens") && !hasDetails) {
		return nil, errors.New("CSV 需包含 Date、Model 和 Total Tokens，或用输入及输出列代替总量")
	}
	if split != plain || split && has("input tokens") {
		return nil, errors.New("请提供 Input Tokens 或完整的一对缓存写入输入列")
	}
	if split && has("cache write") {
		return nil, errors.New("CSV 含重复的缓存写入列")
	}
	return h, nil
}

func (h cursorHeader) field(row []string, name string) string {
	if i, ok := h[name]; ok {
		return strings.TrimSpace(row[i])
	}
	return ""
}

// Empty numeric cells mean missing data. Quoted thousands separators are
// allowed only in conventional groups of three. Cap before adding buckets.
func cursorNumber(s string) (int64, bool) {
	if s == "" {
		return 0, true
	}
	if len(s) > 32 {
		return 0, false
	}
	if strings.Contains(s, ",") {
		parts := strings.Split(s, ",")
		for j, part := range parts {
			if len(part) == 0 || len(part) > 3 || (j > 0 && len(part) != 3) {
				return 0, false
			}
		}
		s = strings.Join(parts, "")
	}
	n, err := strconv.ParseUint(s, 10, 53)
	return int64(n), err == nil
}

var legacyGrokRequest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (h cursorHeader) tokens(row []string, e *Event) error {
	var values [7]int64
	for i, col := range []string{"total tokens", "input tokens", "output tokens", "cache read", "input (w/ cache write)", "input (w/o cache write)", "cache write"} {
		v, ok := cursorNumber(h.field(row, col))
		if !ok {
			return errors.New("Token 数必须是非负整数")
		}
		values[i] = v
	}
	total, input, output, cached, with, without := values[0], values[1], values[2], values[3], values[4], values[5]
	e.RawTotal = total
	write, writeKnown := values[6], h.field(row, "cache write") != ""
	readKnown := h.field(row, "cache read") != ""
	hasTotal := h.field(row, "total tokens") != ""
	_, split := h["input (w/ cache write)"]
	hasInput := h.field(row, "input tokens") != "" ||
		(split && (h.field(row, "input (w/ cache write)") != "" || h.field(row, "input (w/o cache write)") != ""))
	if !hasInput || h.field(row, "output tokens") == "" {
		if !hasTotal || max(input, cached+write, with+cached, without+cached)+output > total {
			return errors.New("缺少完整的输入、输出或有效总量")
		}
		e.Unsplit = total
		return nil
	}
	if split {
		// Disjoint input buckets plus cache reads. If the export provides
		// an inclusive write column, its reported total disambiguates it.
		input = with + without + cached
		e.PlainKnown = h.field(row, "input (w/o cache write)") != ""
		e.PlainInput = without
		writeKnown = h.field(row, "input (w/ cache write)") != ""
		if writeKnown {
			write = with
		}
		if hasTotal && without <= with && with+cached+output == total {
			input = with + cached
			if writeKnown {
				write = with - without
			}
		}
	} else if hasTotal && input+cached+output == total {
		// Some exporters put only uncached tokens under Input Tokens.
		input += cached
	} else if hasTotal && input+cached+write+output == total {
		input += cached + write
	}
	if cached+write > input || hasTotal && input+output != total {
		return errors.New("输入、缓存读写、输出与总量不一致")
	}
	// Legacy anonymized Grok slices filled missing reads with zero and
	// folded writes into input. Only original billing items can attest zeros.
	if _, legacy := h["usage type"]; legacy && len(h) == 9 && !split && !writeKnown && cached == 0 &&
		h.field(row, "product") == "cursor" && legacyGrokRequest.MatchString(h.field(row, "request id")) {
		readKnown = false
	}
	e.Input, e.Cached, e.Output = input, cached, output
	e.ReadKnown, e.WriteKnown, e.CacheWrite = readKnown, writeKnown, write
	return nil
}

// ParseCursorCSV is shared by directory discovery and HTTP upload. All rows
// are validated before emitting. Errors never contain fields from the file.
func ParseCursorCSV(_ string, r io.Reader, emit func(Event), _ func(Quota)) error {
	limit := &io.LimitedReader{R: r, N: MaxCursorBytes + 1}
	b := bufio.NewReader(limit)
	if p, _ := b.Peek(3); string(p) == "\xef\xbb\xbf" {
		_, _ = b.Discard(3)
	}
	c := csv.NewReader(b)
	c.TrimLeadingSpace, c.ReuseRecord = true, true
	record, err := c.Read()
	if err != nil {
		return errors.New("未读到有效的 CSV 表头")
	}
	h, err := cursorColumns(record)
	if err != nil {
		return err
	}
	var events []Event
	counts := map[string]int{}
	requests := map[string]string{}
	latest := time.Now().Add(24 * time.Hour)
	for n := 2; ; n++ {
		row, err := c.Read()
		if limit.N == 0 {
			return errors.New("CSV 文件不能超过 8 MB")
		}
		if err == io.EOF {
			break
		}
		if n > 50001 {
			return errors.New("每次最多导入 50,000 条记录")
		}
		if err != nil {
			return fmt.Errorf("CSV 第 %d 条记录格式或列数有误", n)
		}
		e := Event{Agent: "Cursor", Provider: "未识别"}
		if err := h.tokens(row, &e); err != nil {
			return fmt.Errorf("CSV 第 %d 条记录有误，%w", n, err)
		}
		total := e.Input + e.Output + e.Unsplit
		if total > 100_000_000_000 {
			return fmt.Errorf("CSV 第 %d 条记录的 Token 总量异常", n)
		}
		if total == 0 {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, h.field(row, "date"))
		if err != nil || at.Unix() <= 0 || at.After(latest) {
			return fmt.Errorf("CSV 第 %d 条记录需使用有效的带时区时间，如 2026-01-01T12:00:00Z", n)
		}
		model := h.field(row, "model")
		if model == "" || len(model) > 160 || !utf8.ValidString(model) || strings.IndexFunc(model, unicode.IsControl) >= 0 {
			return fmt.Errorf("CSV 第 %d 条记录的模型名称无效", n)
		}
		// Do not keep a substring pointing into a whole CSV row.
		e.Model, e.At = strings.Clone(model), at.Unix()
		signature := Hash("cursor-csv", at.UTC().Format(time.RFC3339Nano), model, strconv.FormatInt(total, 10))
		if id := h.field(row, "request id"); id != "" {
			e.ID = Hash("cursor-request", id)
			details := Hash(signature, strconv.FormatInt(e.Input, 10), strconv.FormatInt(e.Output, 10),
				strconv.FormatInt(e.Cached, 10), strconv.FormatInt(e.CacheWrite, 10),
				strconv.FormatBool(e.ReadKnown), strconv.FormatBool(e.WriteKnown),
				strconv.FormatInt(e.PlainInput, 10), strconv.FormatBool(e.PlainKnown))
			if prev, ok := requests[e.ID]; ok {
				if prev != details {
					return fmt.Errorf("CSV 第 %d 条记录与同一请求的已有数据冲突", n)
				}
				continue
			}
			requests[e.ID] = details
		} else {
			// Use occurrence within an equal group, not absolute line or file
			// name. This preserves simultaneous calls across overlapping exports.
			counts[signature]++
			e.ID = Hash(signature, strconv.Itoa(counts[signature]))
		}
		events = append(events, e)
	}
	if len(events) == 0 {
		return errors.New("CSV 中没有可用的正数 Token 记录")
	}
	for _, e := range events {
		emit(e)
	}
	return nil
}
