package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func writeScript(t *testing.T, name, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckBinary(t *testing.T) {
	singBox := writeScript(t, "sing-box", "#!/bin/sh\necho 'sing-box version 1.14.4'\n", 0o700)
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{"a sing-box", singBox, false},
		{"relative path", "sing-box", true},
		{"missing file", filepath.Join(t.TempDir(), "nope"), true},
		{"a directory", t.TempDir(), true},
		{"not executable", writeScript(t, "sing-box", "#!/bin/sh\necho 'sing-box version 1'\n", 0o600), true},
		{"some other program", writeScript(t, "tool", "#!/bin/sh\necho 'hello'\n", 0o700), true},
		{"fails on version", writeScript(t, "broken", "#!/bin/sh\nexit 3\n", 0o700), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckBinary(context.Background(), tt.path); (err != nil) != tt.wantErr {
				t.Errorf("CheckBinary(%q) = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
		})
	}
}

func TestCheckBinaryFileDoesNotRun(t *testing.T) {
	// 只看文件：一个运行起来会留下痕迹的脚本，检查之后痕迹不该存在。
	marker := filepath.Join(t.TempDir(), "ran")
	script := writeScript(t, "sing-box", "#!/bin/sh\ntouch "+marker+"\n", 0o700)
	if err := CheckBinaryFile(script); err != nil {
		t.Fatalf("CheckBinaryFile = %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("CheckBinaryFile executed the program")
	}
	for _, p := range []string{"sing-box", filepath.Join(t.TempDir(), "nope"), t.TempDir(), writeScript(t, "x", "#!/bin/sh\n", 0o600)} {
		if err := CheckBinaryFile(p); err == nil {
			t.Errorf("CheckBinaryFile(%q) = nil, want an error", p)
		}
	}
}
