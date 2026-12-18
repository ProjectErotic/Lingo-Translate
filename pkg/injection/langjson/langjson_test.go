package langjson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lingo-translate/pkg/fontassets"
	"lingo-translate/pkg/model"
)

func writeGame(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	langDir := filepath.Join(dir, "lang")
	if err := os.MkdirAll(filepath.Join(langDir, "fonts"), 0755); err != nil {
		t.Fatal(err)
	}
	eng := `{
    "lang_gui_yes": "Yes",
    "lang_gui_no": "No",
    "lang_dialogue_0": ["First line", "Second line"],
    "lang_number": 42
}`
	support := `[
    {"lang_name": "eng", "fonts": -1},
    {"lang_name": "zh", "fonts": {
        "base": {"font": "zh.otf", "size": 30},
        "base_small": {"font": "zh.otf", "size": 14},
        "battle": {"font": "zh.otf", "size": 11}
    }}
]`
	if err := os.WriteFile(filepath.Join(langDir, "eng.json"), []byte(eng), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(langDir, "support.json"), []byte(support), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeployAddsLanguageWithoutTouchingSource(t *testing.T) {
	dir := writeGame(t)
	engBefore, _ := os.ReadFile(filepath.Join(dir, "lang", "eng.json"))

	entries := []model.TextEntry{
		{ID: "lang_gui_yes", Source: "Yes", Target: "ใช่"},
		{ID: "lang_gui_no", Source: "No", Target: ""}, // untranslated stays source
		{ID: "lang_dialogue_0[0]", Source: "First line", Target: "บรรทัดแรก"},
		{ID: "lang_dialogue_0[1]", Source: "Second line", Target: "บรรทัดที่สอง"},
		{ID: "lang/eng.json:lang_gui_yes", Source: "Yes", Target: "ใช่"}, // patch-style ID
	}
	if err := Deploy(dir, entries, DeployOptions{LanguageName: "Thai"}); err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}

	// Source file untouched
	engAfter, _ := os.ReadFile(filepath.Join(dir, "lang", "eng.json"))
	if string(engBefore) != string(engAfter) {
		t.Fatalf("source eng.json was modified")
	}

	// Target file written with translated values, source fallback for untranslated
	raw, err := os.ReadFile(filepath.Join(dir, "lang", "tha.json"))
	if err != nil {
		t.Fatalf("tha.json missing: %v", err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out["lang_gui_yes"] != "ใช่" || out["lang_gui_no"] != "No" {
		t.Errorf("unexpected string values: %v / %v", out["lang_gui_yes"], out["lang_gui_no"])
	}
	arr, ok := out["lang_dialogue_0"].([]interface{})
	if !ok || len(arr) != 2 || arr[0] != "บรรทัดแรก" || arr[1] != "บรรทัดที่สอง" {
		t.Errorf("array not preserved/translated: %#v", out["lang_dialogue_0"])
	}
	if out["lang_number"] != float64(42) {
		t.Errorf("non-string value lost: %#v", out["lang_number"])
	}

	// support.json: original blocks kept, tha registered with Thai font + template sizes
	supRaw, _ := os.ReadFile(filepath.Join(dir, "lang", "support.json"))
	var blocks []map[string]interface{}
	if err := json.Unmarshal(supRaw, &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 3 || blocks[0]["lang_name"] != "eng" || blocks[1]["lang_name"] != "zh" {
		t.Fatalf("existing support.json blocks damaged: %v", blocks)
	}
	tha := blocks[2]
	if tha["lang_name"] != "tha" {
		t.Errorf("expected tha block, got %v", tha["lang_name"])
	}
	fonts, ok := tha["fonts"].(map[string]interface{})
	if !ok {
		t.Fatalf("tha fonts block missing: %#v", tha["fonts"])
	}
	base, _ := fonts["base"].(map[string]interface{})
	if base["font"] != thaiFontName || base["size"] != float64(30) {
		t.Errorf("base font wants %s/30 (zh template), got %#v", thaiFontName, base)
	}
	small, _ := fonts["base_small"].(map[string]interface{})
	battle, _ := fonts["battle"].(map[string]interface{})
	if small["size"] != float64(14) || battle["size"] != float64(11) {
		t.Errorf("small/battle sizes not copied from template: %#v / %#v", small, battle)
	}

	fontPath := filepath.Join(dir, "lang", "fonts", thaiFontName)
	fi, err := os.Stat(fontPath)
	if err != nil || fi.Size() != int64(len(fontassets.ThaiLightCompact)) {
		t.Errorf("Thai font not installed: %v", err)
	}

	// Redeploy: keeps manual target and does not duplicate the support block
	out["lang_gui_no"] = "ไม่"
	manual, _ := json.Marshal(out)
	if err := os.WriteFile(filepath.Join(dir, "lang", "tha.json"), manual, 0644); err != nil {
		t.Fatal(err)
	}
	if err := Deploy(dir, entries[:1], DeployOptions{LanguageName: "Thai"}); err != nil {
		t.Fatalf("redeploy failed: %v", err)
	}
	raw2, _ := os.ReadFile(filepath.Join(dir, "lang", "tha.json"))
	var out2 map[string]interface{}
	_ = json.Unmarshal(raw2, &out2)
	if out2["lang_gui_no"] != "ไม่" {
		t.Errorf("redeploy dropped manual target: %#v", out2["lang_gui_no"])
	}
	supRaw2, _ := os.ReadFile(filepath.Join(dir, "lang", "support.json"))
	var blocks2 []map[string]interface{}
	_ = json.Unmarshal(supRaw2, &blocks2)
	if len(blocks2) != 3 {
		t.Errorf("redeploy duplicated support block: %d blocks", len(blocks2))
	}
}

func TestDetect(t *testing.T) {
	dir := writeGame(t)
	if !Detect(dir) {
		t.Error("Detect should accept lang/support.json")
	}
	if Detect(t.TempDir()) {
		t.Error("Detect should reject a dir without lang/support.json")
	}
}

func TestPackageExtrasShipsFontAndRegistration(t *testing.T) {
	dir := writeGame(t)
	files, block, err := PackageExtras(dir, DeployOptions{LanguageName: "Thai"})
	if err != nil {
		t.Fatalf("PackageExtras: %v", err)
	}
	if len(files) != 1 || files[0].Path != "lang/fonts/"+thaiFontName {
		t.Fatalf("unexpected files: %+v", files)
	}
	if len(files[0].Data) != len(fontassets.ThaiLightCompact) {
		t.Errorf("font payload size %d != embedded %d", len(files[0].Data), len(fontassets.ThaiLightCompact))
	}
	if block["lang_name"] != "tha" {
		t.Errorf("lang_name = %v", block["lang_name"])
	}
	fonts, ok := block["fonts"].(map[string]interface{})
	if !ok {
		t.Fatalf("fonts block missing: %v", block)
	}
	base, _ := fonts["base"].(map[string]interface{})
	if base["font"] != thaiFontName || base["size"] != float64(30) {
		t.Errorf("fonts base should reuse zh template (30): %#v", base)
	}
}
