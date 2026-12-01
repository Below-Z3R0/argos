package resources

import (
	"os"
	"path/filepath"
	"testing"
)

// TestVendorOf fixes the PCI vendor table. The IDs come from the PCI-SIG
// registry; anything else must fall back to "unknown" so the card is dropped
// by detectIn instead of being reported as a device Argos cannot drive.
func TestVendorOf(t *testing.T) {
	cases := map[string]string{
		"0x10de":   "nvidia",
		"0x1002":   "amd",
		"0x8086":   "intel",
		"0x1234":   "unknown",
		"":         "unknown",
		"0x10de\n": "nvidia",  // TrimSpace
		" 0x8086 ": "intel",   // TrimSpace
		"0X10DE":   "nvidia",  // ToLower
		"nvidia":   "unknown", // not a PCI id
		"0x10deX":  "unknown", // not a PCI id
	}
	for in, want := range cases {
		if got := vendorOf(in); got != want {
			t.Errorf("vendorOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestDriverOf fixes the uevent parsing: the first line starting with
// "DRIVER=" wins, and a uevent without that line yields "".
func TestDriverOf(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simple", "DRIVER=i915\n", "i915"},
		{"no trailing newline", "DRIVER=nvidia", "nvidia"},
		{"not the first line", "MODALIAS=pci:v00008086\nDRIVER=nvidia\n", "nvidia"},
		{"empty value", "DRIVER=\n", ""},
		{"no DRIVER line", "MODALIAS=pci:v00008086\n", ""},
		{"empty", "", ""},
		{"similar prefix is not DRIVER", "DRIVERS=nvidia\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := driverOf(c.in); got != c.want {
				t.Fatalf("driverOf(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestReadTrim fixes the "read a file, or return empty" contract used for
// every optional attribute (product_name, uevent, vendor).
func TestReadTrim(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "product_name")
	if err := os.WriteFile(p, []byte("  NVIDIA GeForce RTX 3060 \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readTrim(p); got != "NVIDIA GeForce RTX 3060" {
		t.Fatalf("readTrim = %q", got)
	}
	if got := readTrim(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("readTrim(missing) = %q, want empty", got)
	}
}

// TestGPUProviderAndDedicated fixes the vendor -> execution provider map and
// the discrete/integrated classification.
func TestGPUProviderAndDedicated(t *testing.T) {
	cases := []struct {
		vendor    string
		provider  string
		dedicated bool
	}{
		{"nvidia", "CUDA", true},
		{"amd", "ROCM", true},
		{"intel", "OpenVINO", false},
		{"unknown", "CPU", false},
		{"", "CPU", false},
	}
	for _, c := range cases {
		g := GPU{Vendor: c.vendor}
		if got := g.Provider(); got != c.provider {
			t.Errorf("Provider(%q) = %q, want %q", c.vendor, got, c.provider)
		}
		if got := g.Dedicated(); got != c.dedicated {
			t.Errorf("Dedicated(%q) = %v, want %v", c.vendor, got, c.dedicated)
		}
	}
}

// TestBestSelection fixes the auto-selection order: discrete first, then the
// first card in the list, then nothing.
func TestBestSelection(t *testing.T) {
	if _, ok := Best(nil); ok {
		t.Fatal("Best(nil) must report no GPU")
	}
	if _, ok := Best([]GPU{}); ok {
		t.Fatal("Best(empty) must report no GPU")
	}
	// No discrete card: the first one in the list wins.
	g, ok := Best([]GPU{{Index: 0, Vendor: "intel"}, {Index: 1, Vendor: "intel"}})
	if !ok || g.Index != 0 {
		t.Fatalf("Best(integrated) = %+v ok=%v", g, ok)
	}
	// A discrete card wins even when it is not the first one.
	g, ok = Best([]GPU{{Index: 0, Vendor: "intel"}, {Index: 1, Vendor: "nvidia"}})
	if !ok || g.Vendor != "nvidia" {
		t.Fatalf("Best(mixed) = %+v ok=%v", g, ok)
	}
	// An unknown vendor is still a card: it is returned, and it maps to CPU.
	g, ok = Best([]GPU{{Index: 0, Vendor: "unknown"}})
	if !ok || g.Provider() != "CPU" {
		t.Fatalf("Best(unknown) = %+v ok=%v", g, ok)
	}
}

// TestDetectInFilters covers every entry the scan must drop: connectors
// (cardN-<connector>), non-card entries, names that are not a number, cards
// with an unknown vendor and cards with no device directory.
func TestDetectInFilters(t *testing.T) {
	root := fixture(t, map[string]map[string]string{
		"card0":      {"vendor": "0x8086\n", "uevent": "DRIVER=i915\n"},
		"card1":      {"vendor": "0x10de\n", "uevent": "DRIVER=nvidia\n", "product_name": "RTX 3060\n"},
		"card2":      {"vendor": "0x1234\n"}, // unknown vendor -> dropped
		"card3":      {},                     // no vendor file -> dropped
		"cardfoo":    {},                     // index is not a number -> dropped
		"card1-DP-1": {"vendor": "0x10de\n"}, // connector -> dropped
		"renderD128": {"vendor": "0x10de\n"}, // not a card -> dropped
	})
	gpus := detectIn(root)
	if len(gpus) != 2 {
		t.Fatalf("expected 2 gpus, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Index != 0 || gpus[0].Vendor != "intel" || gpus[0].Driver != "i915" {
		t.Fatalf("card0 = %+v", gpus[0])
	}
	if gpus[1].Index != 1 || gpus[1].Vendor != "nvidia" || gpus[1].Driver != "nvidia" {
		t.Fatalf("card1 = %+v", gpus[1])
	}
	if gpus[1].Name != "RTX 3060" {
		t.Fatalf("card1 name = %q", gpus[1].Name)
	}
}

// TestDedicatedFollowsTheHardwareNotTheVendor pins BUG-05 (LOW): Dedicated()
// used to answer by vendor, so an AMD APU integrated in the CPU counted as
// "dedicated" and Best() picked it over a real dGPU.
//
// Closed: the scan records what the hardware says. A discrete card has
// dedicated VRAM and the driver publishes its size (mem_info_vram); an APU
// has none. When the driver publishes nothing there is no evidence and the
// old vendor rule is the fallback, so a hand-built GPU keeps behaving as
// before.
func TestDedicatedFollowsTheHardwareNotTheVendor(t *testing.T) {
	root := fixture(t, map[string]map[string]string{
		// AMD APU: integrated, the driver publishes 0 bytes of VRAM.
		"card0": {"vendor": "0x1002\n", "uevent": "DRIVER=amdgpu\n", "mem_info_vram": "0\n"},
		// AMD dGPU: 8 GB of dedicated VRAM.
		"card1": {"vendor": "0x1002\n", "uevent": "DRIVER=amdgpu\n", "mem_info_vram": "8589934592\n"},
		// Intel iGPU: no VRAM attribute at all.
		"card2": {"vendor": "0x8086\n", "uevent": "DRIVER=i915\n"},
	})
	gpus := detectIn(root)
	if len(gpus) != 3 {
		t.Fatalf("expected 3 gpus, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Dedicated() {
		t.Errorf("card0 (APU de AMD, 0 bytes de VRAM) = dedicada: %+v", gpus[0])
	}
	if !gpus[1].Dedicated() {
		t.Errorf("card1 (dGPU de AMD, 8 GB de VRAM) = integrada: %+v", gpus[1])
	}
	if gpus[2].Dedicated() {
		t.Errorf("card2 (iGPU de Intel) = dedicada: %+v", gpus[2])
	}

	// Best() tiene que elegir la dGPU de verdad, no la APU.
	best, ok := Best(gpus)
	if !ok || best.Index != 1 {
		t.Fatalf("Best() = %+v ok=%v, want la dGPU (index 1)", best, ok)
	}
}

// TestDedicatedFallsBackToTheVendorWithoutEvidence fixes the fallback: a GPU
// that nobody scanned has no hardware evidence, so the vendor rule decides —
// the same answer it gave before the fix, for a card that was never in
// sysfs.
func TestDedicatedFallsBackToTheVendorWithoutEvidence(t *testing.T) {
	if !(GPU{Vendor: "nvidia"}).Dedicated() {
		t.Error("una GPU construida a mano con vendor nvidia debe seguir siendo dedicada")
	}
	if !(GPU{Vendor: "amd"}).Dedicated() {
		t.Error("una GPU construida a mano con vendor amd debe seguir siendo dedicada")
	}
	if (GPU{Vendor: "intel"}).Dedicated() {
		t.Error("una GPU construida a mano con vendor intel no debe ser dedicada")
	}
	if (GPU{Vendor: "unknown"}).Dedicated() {
		t.Error("una GPU desconocida no puede ser dedicada")
	}
}

// TestDedicatedIgnoresAnUnparsableVRAM pins the "no evidence" case of a
// driver that publishes a file the module cannot read: that is not
// "integrated", it is "I don't know", and the vendor rule decides.
func TestDedicatedIgnoresAnUnparsableVRAM(t *testing.T) {
	root := fixture(t, map[string]map[string]string{
		"card0": {"vendor": "0x1002\n", "mem_info_vram": "mucha vram\n"},
	})
	gpus := detectIn(root)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
	if !gpus[0].Dedicated() {
		t.Errorf("VRAM ilegible debe caer al regla del vendor: %+v", gpus[0])
	}
}

// writeFile writes a file, creating the directories it needs.
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestGPUNameFallsBackToTheNvidiaModel pins BUG-17 (LOW): the only source
// the module read for the name was `product_name`, which in practice only
// exists on some amdgpu server cards. The name of an NVIDIA card lives in
// /proc/driver/nvidia/gpus/<slot>/information.
//
// Closed: the name falls back to the driver's own file, and to the PCI id
// when the driver publishes no name at all. A card with no name source
// keeps an empty name (no invented strings).
func TestGPUNameFallsBackToTheNvidiaModel(t *testing.T) {
	nvidia := t.TempDir()
	writeFile(t, filepath.Join(nvidia, "0000:01:00.0", "information"),
		"Model: \tNVIDIA GeForce RTX 3060\nIRQ: \t11\n")
	restore := setNvidiaInfoRoot(nvidia)
	defer restore()

	root := fixture(t, map[string]map[string]string{
		"card0": {
			"vendor": "0x10de\n",
			"uevent": "DRIVER=nvidia\nPCI_ID=10DE:2504\nPCI_SLOT_NAME=0000:01:00.0\n",
		},
	})
	gpus := detectIn(root)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Name != "NVIDIA GeForce RTX 3060" {
		t.Fatalf("Name = %q, want %q", gpus[0].Name, "NVIDIA GeForce RTX 3060")
	}
}

// TestGPUNameFallsBackToThePCIID pins the last resort of BUG-17's fix: a
// driver that publishes no name still leaves the card identifiable, so the
// name is the PCI id. It is not a marketing name, but it is a fact about the
// hardware, and it is better than an empty string in `argosctl resources`.
func TestGPUNameFallsBackToThePCIID(t *testing.T) {
	restore := setNvidiaInfoRoot(t.TempDir())
	defer restore()

	root := fixture(t, map[string]map[string]string{
		"card0": {
			"vendor": "0x8086\n",
			"uevent": "DRIVER=i915\nPCI_ID=8086:46A3\nPCI_SLOT_NAME=0000:00:02.0\n",
		},
	})
	gpus := detectIn(root)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Name != "8086:46A3" {
		t.Fatalf("Name = %q, want %q", gpus[0].Name, "8086:46A3")
	}
}

// TestGPUNameKeepsProductNameWhenItExists pins the priority: the driver's
// own name file wins over the PCI id.
func TestGPUNameKeepsProductNameWhenItExists(t *testing.T) {
	restore := setNvidiaInfoRoot(t.TempDir())
	defer restore()

	root := fixture(t, map[string]map[string]string{
		"card0": {
			"vendor":       "0x1002\n",
			"product_name": "Radeon Pro W7900\n",
			"uevent":       "DRIVER=amdgpu\nPCI_ID=1002:74BF\n",
		},
	})
	gpus := detectIn(root)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Name != "Radeon Pro W7900" {
		t.Fatalf("Name = %q, want %q", gpus[0].Name, "Radeon Pro W7900")
	}
}

// TestGPUNameEmptyWithoutAnySource pins that nothing is invented: a card
// with no name source at all keeps an empty name.
func TestGPUNameEmptyWithoutAnySource(t *testing.T) {
	restore := setNvidiaInfoRoot(t.TempDir())
	defer restore()

	root := fixture(t, map[string]map[string]string{
		"card0": {"vendor": "0x8086\n"},
	})
	gpus := detectIn(root)
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Name != "" {
		t.Fatalf("Name = %q, want empty (no hay fuente de nombre)", gpus[0].Name)
	}
}

// TestDetectInSortsByNumericIndex fixes the ordering: card9 must come before
// card10, even though the lexicographic order of the directory is the
// opposite.
func TestDetectInSortsByNumericIndex(t *testing.T) {
	root := fixture(t, map[string]map[string]string{
		"card10": {"vendor": "0x10de\n"},
		"card9":  {"vendor": "0x8086\n"},
	})
	gpus := detectIn(root)
	if len(gpus) != 2 {
		t.Fatalf("expected 2 gpus, got %d: %+v", len(gpus), gpus)
	}
	if gpus[0].Index != 9 || gpus[1].Index != 10 {
		t.Fatalf("not sorted by numeric index: %+v", gpus)
	}
}

// TestDetectWithErrorDistinguishesNoGPUFromCannotLook pins BUG-09 (LOW):
// Detect() returned nil for every failure of the scan — a missing
// /sys/class/drm, a permission error, a container without the host mounted
// — and the caller read that as "this machine has no GPU".
//
// Closed: DetectWithError() says what happened. Detect() keeps its old
// behaviour (nil, no error) so its callers do not change.
func TestDetectWithErrorDistinguishesNoGPUFromCannotLook(t *testing.T) {
	// A root that does not exist: "no puedo mirar".
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := detectInWithError(missing); err == nil {
		t.Fatal("un root inexistente tiene que dar error: no es 'no hay GPU'")
	}

	// A root that is a file, not a directory: also "no puedo mirar".
	notADir := filepath.Join(t.TempDir(), "file")
	writeFile(t, notADir, "x")
	if _, err := detectInWithError(notADir); err == nil {
		t.Fatal("un root que no es un directorio tiene que dar error")
	}

	// An empty directory: "no hay GPU", y no es un error.
	root := t.TempDir()
	gpus, err := detectInWithError(root)
	if err != nil {
		t.Fatalf("un directorio vacío no es un error: %v", err)
	}
	if len(gpus) != 0 {
		t.Fatalf("expected 0 gpus, got %d: %+v", len(gpus), gpus)
	}

	// Un directorio con tarjetas: funciona y no da error.
	root = fixture(t, map[string]map[string]string{
		"card0": {"vendor": "0x8086\n", "uevent": "DRIVER=i915\n"},
	})
	gpus, err = detectInWithError(root)
	if err != nil {
		t.Fatalf("un directorio con tarjetas no es un error: %v", err)
	}
	if len(gpus) != 1 {
		t.Fatalf("expected 1 gpu, got %d: %+v", len(gpus), gpus)
	}
}

// TestDetectKeepsSwallowingTheError pins that the old entry point did not
// change: Detect() returns nil and no error, exactly as before.
func TestDetectKeepsSwallowingTheError(t *testing.T) {
	if gpus := detectIn(filepath.Join(t.TempDir(), "does-not-exist")); gpus != nil {
		t.Fatalf("expected nil for a missing root, got %+v", gpus)
	}
}

// TestDetectInMissingRoot fixes the behaviour when /sys/class/drm does not
// exist (non-Linux, container without the host mounted): no error, no cards.
func TestDetectInMissingRoot(t *testing.T) {
	if gpus := detectIn(filepath.Join(t.TempDir(), "does-not-exist")); gpus != nil {
		t.Fatalf("expected nil for a missing root, got %+v", gpus)
	}
}

// TestDetectOnThisMachine exercises the public Detect() against the real
// /sys/class/drm. It asserts invariants only: the machine may have any GPU
// (or none), but whatever comes back must be well formed and sorted.
func TestDetectOnThisMachine(t *testing.T) {
	gpus := Detect()
	for i, g := range gpus {
		switch g.Vendor {
		case "nvidia", "amd", "intel":
		default:
			t.Errorf("gpu %d has unknown vendor %q", i, g.Vendor)
		}
		if g.Index < 0 {
			t.Errorf("gpu %d has negative index %d", i, g.Index)
		}
		if g.Provider() == "" {
			t.Errorf("gpu %d has no provider", i)
		}
		if i > 0 && gpus[i-1].Index >= g.Index {
			t.Errorf("gpus not sorted by index: %+v", gpus)
		}
	}
}
