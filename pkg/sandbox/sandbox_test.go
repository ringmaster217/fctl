package sandbox

import (
	"io"
	"strings"
	"testing"
)

func TestLimitsFor(t *testing.T) {
	if l := DefaultLimits(); l.NanoCPUs != 2e9 || l.MemoryBytes != 4<<30 || l.PIDs != 1024 {
		t.Errorf("defaults %+v", l)
	}
	if l := LimitsFor(8, 16); l.NanoCPUs != 8e9 || l.MemoryBytes != 16<<30 || l.PIDs != 1024 {
		t.Errorf("shape %+v", l)
	}
}

func TestPlatformFor(t *testing.T) {
	for in, want := range map[string]string{"": "", "x86_64": "linux/amd64", "aarch64": "linux/arm64"} {
		if got, err := PlatformFor(in); err != nil || got != want {
			t.Errorf("PlatformFor(%q) = %q %v", in, got, err)
		}
	}
	if _, err := PlatformFor("riscv"); err == nil {
		t.Error("riscv accepted")
	}
}

func TestParseRegistryAuth(t *testing.T) {
	if a, err := ParseRegistryAuth("me:tok:en"); err != nil || a.Username != "me" || a.Password != "tok:en" {
		t.Errorf("%+v %v", a, err)
	}
	for _, bad := range []string{"", "me", ":x", "me:"} {
		if _, err := ParseRegistryAuth(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTarRoundTrip(t *testing.T) {
	r, err := Tar([]File{{Path: "a/b/c.txt", Data: []byte("c")}, {Path: "a/d/", Mode: 0o700}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadTarFile(io.NopCloser(r), "a/b/c.txt", 10)
	if err != nil || string(b) != "c" {
		t.Errorf("%q %v", b, err)
	}
	if _, err := Tar([]File{{Path: "../x"}}); err == nil {
		t.Error("escaping path accepted")
	}
	r, _ = Tar([]File{{Path: "big", Data: []byte(strings.Repeat("x", 100))}})
	if _, err := ReadTarFile(io.NopCloser(r), "big", 10); err == nil {
		t.Error("limit not enforced")
	}
	r, _ = Tar([]File{{Path: "x", Data: []byte("1")}})
	if _, err := ReadTarFile(io.NopCloser(r), "y", 0); err == nil {
		t.Error("missing file found")
	}
}

func TestEnvList(t *testing.T) {
	if got := strings.Join(EnvList(map[string]string{"B": "2", "A": "1"}), ","); got != "A=1,B=2" {
		t.Error(got)
	}
}
