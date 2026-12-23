//go:build darwin && cgo

package collect

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <Security/Security.h>

// Default reads never prompt. Only the explicit one-account action allows
// macOS to ask for permission. Never modify access control ourselves.
static CFDataRef currentCursorLogin(int interactive) {
    #pragma clang diagnostic push
    #pragma clang diagnostic ignored "-Wdeprecated-declarations"
    const void *keys[] = {kSecClass,kSecAttrService,kSecAttrAccount,kSecReturnData,kSecUseAuthenticationUI};
    const void *values[] = {kSecClassGenericPassword,CFSTR("cursor-access-token"),
        CFSTR("cursor-user"),kCFBooleanTrue,kSecUseAuthenticationUIFail};

    CFDictionaryRef query = CFDictionaryCreate(NULL,keys,values,interactive ? 4 : 5,
        &kCFTypeDictionaryKeyCallBacks,&kCFTypeDictionaryValueCallBacks);
    if (!query) return NULL;
    // The legacy macOS keychain may ignore the per-query UI setting.
    // Restrict only this process during the call and restore its prior value.
    Boolean allowed = false;
    if (!interactive && (SecKeychainGetUserInteractionAllowed(&allowed) != errSecSuccess ||
        SecKeychainSetUserInteractionAllowed(false) != errSecSuccess)) {
        CFRelease(query);
        return NULL;
    }
    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query,&result);
    if (!interactive) SecKeychainSetUserInteractionAllowed(allowed);
    #pragma clang diagnostic pop
    CFRelease(query);
    if (status == errSecSuccess && result && CFGetTypeID(result)==CFDataGetTypeID())
        return (CFDataRef)result;
    if (result) CFRelease(result);
    return NULL;
}
*/
import "C"

import (
	"leftcue/internal/keychain"
	"unsafe"
)

const CursorCanAuthorize = true

func cursorSystemLogin(interactive bool) string {
	keychain.Interaction.Lock()
	defer keychain.Interaction.Unlock()
	var prompt C.int
	if interactive {
		prompt = 1
	}
	data := C.currentCursorLogin(prompt)
	if data == 0 {
		return ""
	}
	defer C.CFRelease(C.CFTypeRef(data))
	n := C.CFDataGetLength(data)
	if n <= 0 || n > 32<<10 {
		return ""
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(C.CFDataGetBytePtr(data))), C.int(n))
}
