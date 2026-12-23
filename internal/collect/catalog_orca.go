package collect

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

const orcaCatalogMaxDecoded = 1 << 20

// Only the discovered model list describes capabilities. A configured
// selection, default effort or active session does not establish support.
type orcaCatalogRow struct {
	Agent      string
	Discovered struct {
		At     int64
		Models []struct {
			ID               string
			Efforts          []struct{ Value string }
			SupportsFastMode bool
		}
	}
}

func (row orcaCatalogRow) specs() []ModelSpec {
	var out []ModelSpec
	for _, item := range row.Discovered.Models {
		spec := ModelSpec{ID: item.ID, Fast: item.SupportsFastMode}
		switch row.Agent {
		case "cursor":
			spec.Provider, spec.Agent = "未识别", "Cursor"
		case "pi":
			provider, id, ok := strings.Cut(item.ID, "/")
			if !ok {
				continue
			}
			spec.ID, spec.Provider = id, piProvider(provider)
			if spec.Provider == "未识别" {
				continue
			}
		default:
			return nil
		}
		if spec.ID == "default" {
			continue
		}
		for _, effort := range item.Efforts {
			switch effort.Value {
			case "off", "none", "minimal", "low", "medium", "high", "extra-high", "xhigh", "max", "ultra", "persistent", "false", "true":
				spec.Efforts = append(spec.Efforts, effort.Value)
			}
		}
		out = append(out, spec)
	}
	return out
}

// orcaCatalog consults the checkpointed local model cache only. Ignore unknown
// encodings and incomplete snapshots. Keep one discovery per agent so an older
// configuration cannot restore stale variants to the current model list.
func orcaCatalog(home string) []ModelSpec {
	dir := sessionDir(home, "Library", "Application Support", "orca")
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "agent-model-catalog.db")
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return nil
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)&_pragma=temp_store(MEMORY)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT value FROM "rows"
		WHERE typeof(value)='text' AND length(CAST(value AS BLOB)) BETWEEN 4 AND 131072
		ORDER BY seq DESC LIMIT 64`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	// Orca uses streaming frames with a 2 MiB window even for small lists.
	// Keep the decoded payload limit separate from its window declaration.
	decoder, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderMaxMemory(2<<20), zstd.WithDecodeAllCapLimit(true))
	if err != nil {
		return nil
	}
	defer decoder.Close()
	buf := make([]byte, 0, orcaCatalogMaxDecoded)
	latest := make(map[string]orcaCatalogRow)
	for rows.Next() {
		var value string
		if rows.Scan(&value) != nil {
			return nil
		}
		encoded, ok := strings.CutPrefix(value, "z1:")
		if !ok {
			continue
		}
		compressed, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			continue
		}
		data, err := decoder.DecodeAll(compressed, buf)
		if err != nil {
			continue
		}
		var row orcaCatalogRow
		if json.Unmarshal(data, &row) != nil || (row.Agent != "cursor" && row.Agent != "pi") ||
			len(row.Discovered.Models) == 0 || row.Discovered.At <= latest[row.Agent].Discovered.At {
			continue
		}
		latest[row.Agent] = row
	}
	if rows.Err() != nil {
		return nil
	}
	return mergeCatalogs(latest["cursor"].specs(), latest["pi"].specs())
}
