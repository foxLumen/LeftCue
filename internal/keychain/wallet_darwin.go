//go:build darwin && cgo

package keychain

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <Security/Security.h>
#include <stdlib.h>

// Private, non-synchronizable generic passwords. Use the creating
// application's default access control. Never request broader access.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
static OSStatus walletItem(int provider, CFStringRef ref, CFDataRef value, CFTypeRef *result) {
    Boolean allowed = false;
    if (!ref || SecKeychainGetUserInteractionAllowed(&allowed) != errSecSuccess ||
        SecKeychainSetUserInteractionAllowed(false) != errSecSuccess) return errSecInteractionNotAllowed;
    const void *keys[] = {kSecClass, kSecAttrService, kSecAttrAccount, kSecAttrSynchronizable,
        kSecUseAuthenticationUI, value ? kSecValueData : kSecReturnData};
    CFStringRef service = provider == 2 ? CFSTR("local.leftcue.gemini") :
        provider == 1 ? CFSTR("local.leftcue.bigmodel") : CFSTR("local.leftcue.deepseek");
    const void *values[] = {kSecClassGenericPassword, service, ref,
        kCFBooleanFalse, kSecUseAuthenticationUIFail, value ? (CFTypeRef)value : (CFTypeRef)kCFBooleanTrue};
    CFDictionaryRef query = CFDictionaryCreate(NULL, keys, values, value || result ? 6 : 5,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    OSStatus status = errSecAllocate;
    if (query) {
        if (value) status = SecItemAdd(query, NULL);
        else if (result) status = SecItemCopyMatching(query, result);
        else status = SecItemDelete(query);
        CFRelease(query);
    }
    SecKeychainSetUserInteractionAllowed(allowed);
    return status;
}
#pragma clang diagnostic pop
*/
import "C"

import "unsafe"

type wallet struct{ provider C.int }

func Gemini() Wallet { return wallet{provider: 2} }

func BigModel() Wallet { return wallet{provider: 1} }

func DeepSeek() Wallet { return wallet{} }

func walletReference(reference string) C.CFStringRef {
	if len(reference) != 32 {
		return 0
	}
	return C.CFStringCreateWithBytes(0, (*C.UInt8)(unsafe.Pointer(unsafe.StringData(reference))), C.CFIndex(len(reference)), C.kCFStringEncodingASCII, 0)
}
func (w wallet) Add(reference string, key []byte) bool {
	ref := walletReference(reference)
	if ref == 0 {
		return false
	}
	defer C.CFRelease(C.CFTypeRef(ref))
	if len(key) == 0 || len(key) > 512 {
		return false
	}
	value := C.CFDataCreate(0, (*C.UInt8)(unsafe.Pointer(&key[0])), C.CFIndex(len(key)))
	if value == 0 {
		return false
	}
	defer C.CFRelease(C.CFTypeRef(value))
	if !Interaction.TryLock() {
		return false
	}
	defer Interaction.Unlock()
	return C.walletItem(w.provider, ref, value, nil) == C.errSecSuccess
}
func (w wallet) Load(reference string) ([]byte, bool) {
	ref := walletReference(reference)
	if ref == 0 {
		return nil, false
	}
	defer C.CFRelease(C.CFTypeRef(ref))
	var result C.CFTypeRef
	if !Interaction.TryLock() {
		return nil, false
	}
	status := C.walletItem(w.provider, ref, 0, &result)
	Interaction.Unlock()
	if result == 0 {
		return nil, status == C.errSecItemNotFound
	}
	defer C.CFRelease(result)
	if status != C.errSecSuccess || C.CFGetTypeID(result) != C.CFDataGetTypeID() {
		return nil, false
	}
	data := C.CFDataRef(result)
	n := C.CFDataGetLength(data)
	if n < 1 || n > 512 {
		return nil, false
	}
	return C.GoBytes(unsafe.Pointer(C.CFDataGetBytePtr(data)), C.int(n)), false
}
func (w wallet) Delete(reference string) bool {
	ref := walletReference(reference)
	if ref == 0 {
		return false
	}
	defer C.CFRelease(C.CFTypeRef(ref))
	if !Interaction.TryLock() {
		return false
	}
	defer Interaction.Unlock()
	status := C.walletItem(w.provider, ref, 0, nil)
	return status == C.errSecSuccess || status == C.errSecItemNotFound
}
