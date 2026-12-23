//go:build darwin && cgo

package keychain

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"testing"
)

// Opt in only on a development Mac. Never enumerate existing items.
func TestSyntheticWallet(t *testing.T) {
	if os.Getenv("LEFTCUE_TEST_KEYCHAIN") != "1" {
		t.Skip("requires a local test keychain")
	}
	const sample = "LeftCue non-secret test fixture"
	const second = "LeftCue second non-secret test fixture"
	store, other := DeepSeek(), BigModel()
	if ref := os.Getenv("LEFTCUE_TEST_WALLET_ID"); ref != "" {
		value, missing := store.Load(ref)
		defer clear(value)
		if missing || string(value) != sample {
			t.Fatal("second process did not recover test item")
		}
		value, missing = other.Load(ref)
		defer clear(value)
		if missing || string(value) != second {
			t.Fatal("other provider did not recover its own item")
		}
		return
	}
	var id [16]byte
	rand.Read(id[:])
	ref := hex.EncodeToString(id[:])
	if !store.Add(ref, []byte(sample)) {
		t.Fatal("could not add synthetic item")
	}
	defer func() {
		if !store.Delete(ref) {
			t.Error("cleanup failed")
		}
	}()
	if !other.Add(ref, []byte(second)) {
		t.Fatal("could not isolate provider with the same reference")
	}
	defer func() {
		if !other.Delete(ref) {
			t.Error("second provider cleanup failed")
		}
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSyntheticWallet$")
	cmd.Env = append(os.Environ(), "LEFTCUE_TEST_WALLET_ID="+ref)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reopen: %s", out)
	}
	if !store.Delete(ref) {
		t.Fatal("could not remove synthetic item")
	}
	if key, missing := store.Load(ref); len(key) > 0 || !missing {
		t.Fatal("missing item not detected")
	}
	value, missing := other.Load(ref)
	defer clear(value)
	if missing || string(value) != second {
		t.Fatal("removing a key changed a different provider")
	}
}
