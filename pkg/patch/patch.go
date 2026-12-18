package patch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lingo-translate/pkg/model"
	"lingo-translate/pkg/parser"
)

// PatchPackage represents a lightweight, portable distribution mod package (.patch.json or .patch.json.gz)
type PatchPackage struct {
	FormatVersion string            `json:"format_version"` // "1.0"
	Engine        string            `json:"engine"`         // e.g. "rpgm", "renpy", "unity"
	GameTitle     string            `json:"game_title,omitempty"`
	GameVersion   string            `json:"game_version,omitempty"`
	ChanomhubSlug string            `json:"chanomhub_slug,omitempty"`
	SourceLang    string            `json:"source_lang"`
	TargetLang    string            `json:"target_lang"`
	CreatedAt     time.Time         `json:"created_at"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	Stats         PatchStats        `json:"stats"`
	Entries       []PatchEntry      `json:"entries"`
	// Files are extra files shipped inside the package (e.g. a Thai font for a
	// lang/*.json game). Path is relative to the game root.
	Files []PatchFile `json:"files,omitempty"`
	// Support holds language blocks to upsert into lang/support.json (lang/*
	// .json games register selectable languages there).
	Support []SupportBlock `json:"support,omitempty"`
}

// PatchFile is an extra file distributed with the patch (base64 payload).
type PatchFile struct {
	Path   string `json:"path"`             // e.g. lang/fonts/IBMPlexSansThai-Light.otf
	Data   string `json:"data"`             // base64-encoded bytes
	SHA256 string `json:"sha256,omitempty"` // hex digest of the decoded bytes
}

// SupportBlock is one entry of lang/support.json (keys: lang_name, fonts).
type SupportBlock map[string]interface{}

// PatchStats contains metrics for the patch package
type PatchStats struct {
	TotalEntries      int `json:"total_entries"`
	TranslatedEntries int `json:"translated_entries"`
	UniqueTexts       int `json:"unique_texts"`
}

// PatchEntry represents a single localized string node
type PatchEntry struct {
	FilePath string `json:"file"`
	KeyPath  string `json:"key"`
	Source   string `json:"src"`
	Target   string `json:"tgt"`
}

// SavePatch saves a PatchPackage to disk. Compresses with gzip if target filename ends with .gz
func SavePatch(p *PatchPackage, outputPath string) error {
	dir := filepath.Dir(outputPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory: %w", err)
		}
	}

	f, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", outputPath, err)
	}
	defer f.Close()

	if strings.HasSuffix(outputPath, ".gz") {
		gw, err := gzip.NewWriterLevel(f, gzip.BestCompression)
		if err != nil {
			return fmt.Errorf("failed to initialize gzip writer: %w", err)
		}
		defer gw.Close()

		enc := json.NewEncoder(gw)
		if err := enc.Encode(p); err != nil {
			return fmt.Errorf("failed to encode patch JSON to gzip: %w", err)
		}
		return gw.Flush()
	}

	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	return enc.Encode(p)
}

// LoadPatch loads a PatchPackage from disk, transparently handling gzip decompression
func LoadPatch(patchPath string) (*PatchPackage, error) {
	data, err := os.ReadFile(patchPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read patch file %s: %w", patchPath, err)
	}

	var reader io.Reader = bytes.NewReader(data)

	// Check for gzip magic header (0x1f, 0x8b) or file extension
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gzReader, err := gzip.NewReader(reader)
		if err != nil {
			return nil, fmt.Errorf("failed to create gzip reader: %w", err)
		}
		defer gzReader.Close()
		reader = gzReader
	}

	var pkg PatchPackage
	if err := json.NewDecoder(reader).Decode(&pkg); err != nil {
		return nil, fmt.Errorf("failed to parse patch JSON: %w", err)
	}

	return &pkg, nil
}

// ToModelEntries converts patch entries into model.TextEntry list
func (p *PatchPackage) ToModelEntries() []model.TextEntry {
	entries := make([]model.TextEntry, len(p.Entries))
	for i, pe := range p.Entries {
		entries[i] = model.TextEntry{
			ID:        fmt.Sprintf("%s:%s", pe.FilePath, pe.KeyPath),
			Source:    pe.Source,
			Target:    pe.Target,
			FilePath:  pe.FilePath,
			KeyPath:   pe.KeyPath,
			Status:    model.StatusTranslated,
			UpdatedAt: p.CreatedAt,
		}
	}
	return entries
}

// ApplyPatchToGame directly patches a game directory using the appropriate engine parser
func ApplyPatchToGame(ctx context.Context, patchPath, gameDir, outDir string) error {
	pkg, err := LoadPatch(patchPath)
	if err != nil {
		return err
	}

	var engineParser parser.EngineParser
	if pkg.Engine != "" {
		engineParser, _ = parser.GetParser(pkg.Engine)
	}

	if engineParser == nil {
		engineParser, err = parser.DetectEngine(gameDir)
		if err != nil {
			return fmt.Errorf("failed to detect engine for game directory: %w", err)
		}
	}

	entries := pkg.ToModelEntries()
	dest := outDir
	if dest == "" {
		dest = gameDir
	}

	if err := engineParser.Inject(ctx, gameDir, dest, entries); err != nil {
		return err
	}
	return applyExtras(dest, pkg)
}

// applyExtras writes the package's bundled files and upserts its language
// blocks in lang/support.json so a lang/*.json game gets the font + language
// registration on top of the text file.
func applyExtras(dest string, pkg *PatchPackage) error {
	for _, f := range pkg.Files {
		data, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			return fmt.Errorf("patch file %s: invalid base64: %w", f.Path, err)
		}
		if f.SHA256 != "" {
			sum := sha256.Sum256(data)
			if !strings.EqualFold(hex.EncodeToString(sum[:]), f.SHA256) {
				return fmt.Errorf("patch file %s: sha256 mismatch", f.Path)
			}
		}
		clean := filepath.Clean(f.Path)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("patch file %s: path escapes the game directory", f.Path)
		}
		target := filepath.Join(dest, clean)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return fmt.Errorf("patch file %s: %w", f.Path, err)
		}
		if err := os.WriteFile(target, data, 0644); err != nil {
			return fmt.Errorf("patch file %s: %w", f.Path, err)
		}
	}
	if len(pkg.Support) > 0 {
		if err := upsertSupportFile(filepath.Join(dest, "lang", "support.json"), pkg.Support); err != nil {
			return err
		}
	}
	return nil
}

func upsertSupportFile(supportPath string, blocks []SupportBlock) error {
	data, err := os.ReadFile(supportPath)
	if err != nil {
		return fmt.Errorf("patch registers a language but %s is missing: %w", supportPath, err)
	}
	var existing []map[string]interface{}
	if err := json.Unmarshal(data, &existing); err != nil {
		return fmt.Errorf("failed to parse %s: %w", supportPath, err)
	}
	for _, block := range blocks {
		name, _ := block["lang_name"].(string)
		if name == "" {
			continue
		}
		replaced := false
		for i := range existing {
			if n, _ := existing[i]["lang_name"].(string); n == name {
				for k, v := range block {
					existing[i][k] = v
				}
				replaced = true
				break
			}
		}
		if !replaced {
			entry := make(map[string]interface{}, len(block))
			for k, v := range block {
				entry[k] = v
			}
			existing = append(existing, entry)
		}
	}
	out, err := json.MarshalIndent(existing, "", "    ")
	if err != nil {
		return fmt.Errorf("failed to marshal %s: %w", supportPath, err)
	}
	if err := os.WriteFile(supportPath, out, 0644); err != nil {
		return fmt.Errorf("failed to write %s: %w", supportPath, err)
	}
	return nil
}
