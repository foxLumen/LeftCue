package collect

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
)

// Decode only the named fields. Avoid encoding/json's case-insensitive
// matching and last-key-wins behavior for identity and usage fields.
func quotaFields(data []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool)
	for d.More() {
		tok, err := d.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		dst, ok := fields[key]
		if !ok {
			dst = &cursorIgnored{}
		}
		if d.Decode(dst) != nil {
			return false
		}
	}
	t, err := d.Token()
	return err == nil && t == json.Delim('}') && d.Decode(&cursorIgnored{}) == io.EOF
}

// Claims can reject a mismatched login before a request. They cannot
// authenticate a session. Only a successful provider response can do that.
func quotaClaims(session string, fields map[string]any) bool {
	parts := strings.Split(session, ".")
	if len(session) > 32<<10 || len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	defer clear(payload)
	return quotaFields(payload, fields)
}
