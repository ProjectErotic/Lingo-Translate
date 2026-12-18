// Package langjson installs a non-destructive language into games that ship a
// custom localization system: lang/<code>.json text files registered in
// lang/support.json (Adulttale and other GameMaker data.win games with a lang/
// tree). The original source JSON stays untouched — the deploy writes a new
// <code>.json, appends/updates the language block in support.json and installs
// the Thai font that the game's default font cannot render.
//
// ponytail: no language-selector sprite (spr_gui_language_<code> lives inside
// data.win, not on disk) — the option row still works, only its icon is missing.
package langjson

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lingo-translate/pkg/fontassets"
	"lingo-translate/pkg/model"
	"lingo-translate/pkg/parser/generic"
)

const thaiFontName = "IBMPlexSansThai-Light.otf"

var langCodes = map[string]string{
	"thai": "tha", "th": "tha",
	"english": "eng",
	"japanese": "jpn",
	"chinese": "zh",
	"korean": "kor",
	"spanish": "esp",
	"russian": "rus",
	"portuguese": "ptbr",
}

// DeployOptions configures Deploy.
type DeployOptions struct {
	LanguageName string // display name, e.g. "Thai" (mapped to the game's 3-letter lang code)
	LangCode     string // explicit code, overrides the LanguageName mapping
}

// Detect reports whether the game uses the lang/<code>.json + support.json system.
func Detect(gamePath string) bool {
	fi, err := os.Stat(filepath.Join(gamePath, "lang", "support.json"))
	return err == nil && !fi.IsDir()
}

// ExtraFile is a file that has to travel with a distribution patch (path
// relative to the game root).
type ExtraFile struct {
	Path string
	Data []byte
}

// PackageExtras returns the bundled file(s) and the support.json language block
// a distribution patch needs on top of the text JSON: the Thai font (for the
// Thai target) and the language registration. Mirrors what Deploy installs.
func PackageExtras(gamePath string, opts DeployOptions) ([]ExtraFile, map[string]interface{}, error) {
	if !Detect(gamePath) {
		return nil, nil, fmt.Errorf("no lang/support.json in %s — not a lang/*.json localization game", gamePath)
	}
	code, err := resolveCode(opts)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(filepath.Join(gamePath, "lang", "support.json"))
	if err != nil {
		return nil, nil, err
	}
	var blocks []map[string]interface{}
	if err := json.Unmarshal(data, &blocks); err != nil {
		return nil, nil, fmt.Errorf("failed to parse support.json: %w", err)
	}
	var files []ExtraFile
	var fonts interface{} = -1
	if code == "tha" {
		files = append(files, ExtraFile{
			Path: filepath.ToSlash(filepath.Join("lang", "fonts", thaiFontName)),
			Data: fontassets.ThaiLightCompact,
		})
		fonts = fontsBlock(thaiFontName, findFontsTemplate(blocks))
	}
	return files, map[string]interface{}{"lang_name": code, "fonts": fonts}, nil
}

func resolveCode(opts DeployOptions) (string, error) {
	if c := strings.ToLower(strings.TrimSpace(opts.LangCode)); c != "" {
		return c, nil
	}
	name := strings.ToLower(strings.TrimSpace(opts.LanguageName))
	if c, ok := langCodes[name]; ok {
		return c, nil
	}
	if len(name) >= 2 && len(name) <= 4 && strings.Trim(name, "abcdefghijklmnopqrstuvwxyz") == "" {
		return name, nil
	}
	return "", fmt.Errorf("cannot derive a lang code from %q: pass LangCode", opts.LanguageName)
}

// Deploy writes lang/<code>.json (translated values overlaid on the source
// structure) and registers the language in lang/support.json without changing
// the source language file. The entry ID shape matches the generic parser:
// bare keys for strings and "key[idx]" for array elements; patch-style
// "file:key" IDs are accepted too.
func Deploy(gamePath string, entries []model.TextEntry, opts DeployOptions) error {
	langDir := filepath.Join(gamePath, "lang")
	supportPath := filepath.Join(langDir, "support.json")
	if !Detect(gamePath) {
		return fmt.Errorf("no lang/support.json in %s — not a lang/*.json localization game", gamePath)
	}

	code, err := resolveCode(opts)
	if err != nil {
		return err
	}

	srcPath, err := generic.New().FindPrimarySourceJSON(gamePath)
	if err != nil {
		return err
	}
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil {
		return fmt.Errorf("failed to read source JSON %s: %w", srcPath, err)
	}
	var srcMap map[string]interface{}
	if err := json.Unmarshal(srcBytes, &srcMap); err != nil {
		return fmt.Errorf("failed to parse source JSON %s: %w", srcPath, err)
	}

	targetPath := filepath.Join(langDir, code+".json")

	// Base = previous target file if it exists (keeps manual targets across
	// redeploys), topped up with source keys; then overlay translated entries.
	baseMap := map[string]interface{}{}
	if data, err := os.ReadFile(targetPath); err == nil {
		_ = json.Unmarshal(data, &baseMap)
	}
	for k, v := range srcMap {
		if _, ok := baseMap[k]; !ok {
			baseMap[k] = v
		}
	}

	translations := make(map[string]string)
	for _, e := range entries {
		if e.Target == "" {
			continue
		}
		translations[e.ID] = e.Target
		if e.KeyPath != "" && e.ID != e.KeyPath {
			translations[e.KeyPath] = e.Target
		}
	}

	outMap := make(map[string]interface{}, len(baseMap))
	applied := 0
	for k, v := range baseMap {
		switch val := v.(type) {
		case string:
			if t, ok := translations[k]; ok && t != "" {
				outMap[k] = t
				applied++
			} else {
				outMap[k] = val
			}
		case []interface{}:
			list := make([]interface{}, 0, len(val))
			for idx, item := range val {
				if s, ok := item.(string); ok {
					if t, ok := translations[fmt.Sprintf("%s[%d]", k, idx)]; ok && t != "" {
						list = append(list, t)
						applied++
						continue
					}
					list = append(list, s)
				} else {
					list = append(list, item)
				}
			}
			outMap[k] = list
		default:
			outMap[k] = v
		}
	}

	outBytes, err := json.MarshalIndent(outMap, "", "    ")
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", targetPath, err)
	}
	if err := os.WriteFile(targetPath, outBytes, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", targetPath, err)
	}
	fmt.Printf("[langjson] wrote %d translated strings -> %s\n", applied, targetPath)

	if err := registerLanguage(langDir, supportPath, code); err != nil {
		return err
	}
	fmt.Printf("[langjson] registered lang_name=%q in %s\n", code, supportPath)
	return nil
}

// registerLanguage upserts the language block in support.json. For Thai it
// installs the embedded font into lang/fonts and points the base/base_small/
// battle font entries at it (the game's default font has no Thai glyphs).
func registerLanguage(langDir, supportPath, code string) error {
	data, err := os.ReadFile(supportPath)
	if err != nil {
		return fmt.Errorf("failed to read %s: %w", supportPath, err)
	}
	var blocks []map[string]interface{}
	if err := json.Unmarshal(data, &blocks); err != nil {
		return fmt.Errorf("failed to parse %s: %w", supportPath, err)
	}

	var fonts interface{} = -1
	if code == "tha" {
		fontsDir := filepath.Join(langDir, "fonts")
		if err := os.MkdirAll(fontsDir, 0755); err != nil {
			return fmt.Errorf("failed to create %s: %w", fontsDir, err)
		}
		fontPath := filepath.Join(fontsDir, thaiFontName)
		if _, err := os.Stat(fontPath); os.IsNotExist(err) {
			if err := os.WriteFile(fontPath, fontassets.ThaiLightCompact, 0644); err != nil {
				return fmt.Errorf("failed to install Thai font %s: %w", fontPath, err)
			}
			fmt.Printf("[langjson] installed Thai font -> %s\n", fontPath)
		}
		fonts = fontsBlock(thaiFontName, findFontsTemplate(blocks))
	}

	for i := range blocks {
		if name, _ := blocks[i]["lang_name"].(string); name == code {
			blocks[i]["fonts"] = fonts
			return writeSupport(supportPath, blocks)
		}
	}
	blocks = append(blocks, map[string]interface{}{"lang_name": code, "fonts": fonts})
	return writeSupport(supportPath, blocks)
}

func writeSupport(supportPath string, blocks []map[string]interface{}) error {
	out, err := json.MarshalIndent(blocks, "", "    ")
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", supportPath, err)
	}
	if err := os.WriteFile(supportPath, out, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", supportPath, err)
	}
	return nil
}

// findFontsTemplate returns the first block with a custom-font object so a new
// language reuses the font sizes the game already ships (e.g. the zh block).
func findFontsTemplate(blocks []map[string]interface{}) map[string]interface{} {
	for _, b := range blocks {
		if tpl, ok := b["fonts"].(map[string]interface{}); ok && len(tpl) > 0 {
			return tpl
		}
	}
	return nil
}

func fontsBlock(fontName string, template map[string]interface{}) map[string]interface{} {
	sizes := map[string]float64{"base": 24, "base_small": 12, "battle": 10}
	if template != nil {
		for k := range sizes {
			if sub, ok := template[k].(map[string]interface{}); ok {
				if sz, ok := sub["size"].(float64); ok {
					sizes[k] = sz
				}
			}
		}
	}
	out := make(map[string]interface{}, len(sizes))
	for k, sz := range sizes {
		out[k] = map[string]interface{}{"font": fontName, "size": sz}
	}
	return out
}
