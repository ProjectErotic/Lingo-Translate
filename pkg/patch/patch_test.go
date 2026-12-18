package patch

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSaveAndLoadPatchGz(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "patch_test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	patchFile := filepath.Join(tmpDir, "test.patch.json.gz")

	original := &PatchPackage{
		FormatVersion: "1.0",
		Engine:        "rpgm",
		GameTitle:     "Test Game",
		GameVersion:   "1.0.0",
		ChanomhubSlug: "test-game-slug",
		SourceLang:    "en",
		TargetLang:    "th",
		CreatedAt:     time.Now().Truncate(time.Second),
		Metadata: map[string]string{
			"author": "tester",
		},
		Stats: PatchStats{
			TotalEntries:      2,
			TranslatedEntries: 2,
			UniqueTexts:       2,
		},
		Entries: []PatchEntry{
			{
				FilePath: "data/Actors.json",
				KeyPath:  "1.name",
				Source:   "Harold",
				Target:   "ฮาโรลด์",
			},
			{
				FilePath: "data/Actors.json",
				KeyPath:  "1.profile",
				Source:   "A brave warrior",
				Target:   "นักรบผู้กล้าหาญ",
			},
		},
	}

	if err := SavePatch(original, patchFile); err != nil {
		t.Fatalf("SavePatch failed: %v", err)
	}

	loaded, err := LoadPatch(patchFile)
	if err != nil {
		t.Fatalf("LoadPatch failed: %v", err)
	}

	if loaded.GameTitle != original.GameTitle {
		t.Errorf("expected GameTitle %s, got %s", original.GameTitle, loaded.GameTitle)
	}
	if loaded.ChanomhubSlug != original.ChanomhubSlug {
		t.Errorf("expected ChanomhubSlug %s, got %s", original.ChanomhubSlug, loaded.ChanomhubSlug)
	}
	if len(loaded.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(loaded.Entries))
	}
	if loaded.Entries[0].Target != "ฮาโรลด์" {
		t.Errorf("expected target 'ฮาโรลด์', got '%s'", loaded.Entries[0].Target)
	}
}

func TestApplyPatchExtrasForLangJSONGame(t *testing.T) {
	gameDir := t.TempDir()
	langDir := filepath.Join(gameDir, "lang")
	if err := os.MkdirAll(filepath.Join(langDir, "fonts"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(langDir, "eng.json"), []byte(`{"lang_gui_yes":"Yes"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(langDir, "support.json"), []byte(`[{"lang_name":"eng","fonts":-1}]`), 0644); err != nil {
		t.Fatal(err)
	}

	font := []byte("fake-thai-font-bytes")
	sum := sha256.Sum256(font)
	pkg := &PatchPackage{
		FormatVersion: "1.1",
		Engine:        "generic",
		SourceLang:    "English",
		TargetLang:    "Thai",
		CreatedAt:     time.Now().UTC(),
		Entries: []PatchEntry{
			{FilePath: "lang/eng.json", KeyPath: "lang_gui_yes", Source: "Yes", Target: "ใช่"},
		},
		Files: []PatchFile{{
			Path:   "lang/fonts/IBMPlexSansThai-Light.otf",
			Data:   base64.StdEncoding.EncodeToString(font),
			SHA256: hex.EncodeToString(sum[:]),
		}},
		Support: []SupportBlock{{
			"lang_name": "tha",
			"fonts": map[string]interface{}{
				"base": map[string]interface{}{"font": "IBMPlexSansThai-Light.otf", "size": 24.0},
			},
		}},
	}

	patchFile := filepath.Join(t.TempDir(), "langjson.patch.json.gz")
	if err := SavePatch(pkg, patchFile); err != nil {
		t.Fatalf("SavePatch: %v", err)
	}
	if err := ApplyPatchToGame(context.Background(), patchFile, gameDir, ""); err != nil {
		t.Fatalf("ApplyPatchToGame: %v", err)
	}

	var out map[string]interface{}
	raw, err := os.ReadFile(filepath.Join(langDir, "tha.json"))
	if err != nil {
		t.Fatalf("tha.json missing: %v", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out["lang_gui_yes"] != "ใช่" {
		t.Errorf("tha.json not translated: %v (%v)", out, err)
	}

	gotFont, err := os.ReadFile(filepath.Join(langDir, "fonts", "IBMPlexSansThai-Light.otf"))
	if err != nil || string(gotFont) != string(font) {
		t.Errorf("font not written: %v", err)
	}

	var blocks []map[string]interface{}
	supRaw, _ := os.ReadFile(filepath.Join(langDir, "support.json"))
	if err := json.Unmarshal(supRaw, &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0]["lang_name"] != "eng" || blocks[1]["lang_name"] != "tha" {
		t.Fatalf("support.json blocks wrong: %v", blocks)
	}
	if _, ok := blocks[1]["fonts"].(map[string]interface{}); !ok {
		t.Errorf("tha fonts block missing: %v", blocks[1])
	}
}
