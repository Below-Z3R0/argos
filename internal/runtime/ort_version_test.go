package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

// BUG-5 de embed: el runtime se elegía por orden alfabético. Con 1.29 y 1.31
// da igual, pero con 1.9 y 1.10 elige la vieja.
func TestDiscoverRuntimePicksTheNumericNewest(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"1.9.0", "1.10.0"} {
		dir := filepath.Join(home, "runtime", "onnxruntime-linux-x64-"+v, "lib")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "libonnxruntime.so"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ARGOS_ORT_LIB", "")
	got := DiscoverRuntime(home)
	want := filepath.Join(home, "runtime", "onnxruntime-linux-x64-1.10.0", "lib", "libonnxruntime.so")
	if got != want {
		t.Fatalf("DiscoverRuntime = %s, want %s", got, want)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b []int
		want int
	}{
		{[]int{1, 9}, []int{1, 10}, -1},
		{[]int{1, 10}, []int{1, 9}, 1},
		{[]int{1, 31, 0}, []int{1, 31}, 1},
		{[]int{1, 31}, []int{1, 31}, 0},
		{nil, []int{1}, -1},
	}
	for _, c := range cases {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Errorf("compareVersions(%v, %v) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
