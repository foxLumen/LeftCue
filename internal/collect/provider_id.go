package collect

import (
	"regexp"
	"strings"
)

var providerIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.:|-]{1,128}$`)

// ProviderAccountID is descriptive only. Never use user-supplied IDs to
// associate a wallet, validate billing ownership or replace a local ID.
func ValidProviderAccountID(id string) bool {
	if id == "" {
		return true
	}
	lower := strings.ToLower(id)
	return providerIDPattern.MatchString(id) && !strings.HasPrefix(lower, "sk-") && !strings.HasPrefix(lower, "sk_") && !strings.HasPrefix(lower, "aiza")
}
