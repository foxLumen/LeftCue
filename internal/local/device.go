package local

import (
	"context"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func validDeviceName(name string) bool {
	n := utf8.RuneCountInString(strings.TrimSpace(name))
	return n > 0 && n <= 64 && !strings.ContainsAny(name, "\u2028\u2029\ufffd") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func systemDeviceName() string {
	// Container launchers can supply the host name without mounting host settings.
	if name := os.Getenv("LEFTCUE_DEVICE_NAME"); validDeviceName(name) {
		return strings.TrimSpace(name)
	}
	if runtime.GOOS == "darwin" {
		// ComputerName is the name displayed in System Settings, including spaces.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "ComputerName").Output(); err == nil {
			if name := strings.TrimSpace(string(out)); validDeviceName(name) {
				return name
			}
		}
	}
	if name, err := os.Hostname(); err == nil && validDeviceName(name) {
		return strings.TrimSpace(name)
	}
	return "本机"
}

func (s *Store) deviceHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var name string
		var err error
		if r.Method == http.MethodPut {
			if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "application/json" {
				http.Error(w, "需要 JSON", http.StatusUnsupportedMediaType)
				return
			}
			if decodeStringFields(http.MaxBytesReader(w, r.Body, 2048), map[string]*string{"name": &name}) != 1 ||
				(name != "" && !validDeviceName(name)) {
				http.Error(w, "请输入 1 至 64 个字符的单行设备名称", http.StatusBadRequest)
				return
			}
			name = strings.TrimSpace(name)
			_, err = s.db.ExecContext(r.Context(), "UPDATE local_device SET name=? WHERE id=1", name)
		} else {
			err = s.reader.QueryRowContext(r.Context(), "SELECT name FROM local_device WHERE id=1").Scan(&name)
		}
		if err != nil {
			http.Error(w, "无法访问本地设备设置", http.StatusInternalServerError)
			return
		}
		// The device ID stays local. A custom name also hides the system name.
		custom := name != ""
		if !custom {
			name = systemDeviceName()
		}
		reply(w, map[string]any{"name": name, "custom": custom}, nil)
	}
}
