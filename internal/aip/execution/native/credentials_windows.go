//go:build windows

package native

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// LoadConfig reads Host-owned, user-bound DPAPI authentication. The file is
// never an input artifact or part of the model-visible workspace catalog.
func LoadConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var stored struct {
		Executable, Username, Domain, SID, CacheRoot, PasswordProtected string
	}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), &stored); err != nil {
		return Config{}, fmt.Errorf("invalid native identity configuration")
	}
	encrypted, err := base64.StdEncoding.DecodeString(stored.PasswordProtected)
	if err != nil || len(encrypted) == 0 {
		return Config{}, fmt.Errorf("invalid protected native credentials")
	}
	in := windows.DataBlob{Size: uint32(len(encrypted)), Data: &encrypted[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return Config{}, fmt.Errorf("native identity credentials are unavailable to this Host")
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	plain := unsafe.Slice(out.Data, out.Size)
	defer func() {
		for n := range plain {
			plain[n] = 0
		}
	}()
	return Config{Executable: stored.Executable, Username: stored.Username, Domain: stored.Domain, SID: stored.SID, CacheRoot: stored.CacheRoot, Password: string(plain)}, nil
}
