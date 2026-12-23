// Package keychain stores only LeftCue's own, explicitly confirmed wallet keys.
package keychain

import "sync"

// Interaction serializes changes to the process-wide legacy Keychain UI policy.
var Interaction sync.Mutex

type Wallet interface {
	Add(reference string, key []byte) bool
	Load(reference string) (key []byte, missing bool)
	Delete(reference string) bool
}
