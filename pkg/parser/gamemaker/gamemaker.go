package gamemaker

// GameMaker Studio 2 support for shipped builds: every string constant lives in
// the data.win STRG chunk. The generic parser only handles the Undertale-style
// lang/*.json tree, so games that compile their text into data.win (no lang/
// folder) had no extraction path at all — `lingo extract` failed with
// "could not auto-detect game engine".
//
// ponytail: STRG is located by signature scan because the GEN8 header chunk
// spans the whole file (walking chunks from offset 8 never reaches STRG);
// candidate offsets are validated by table size and pointer bounds. Injection is
// intentionally not offered — data.win strings are addressed by a pointer table
// and code chunk indices, so rewriting lengths in place would corrupt the game.

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lingo-translate/pkg/model"
)

// asciiIdentifier matches single ASCII tokens (node names, resource keys,
// engine symbols).
var asciiIdentifier = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// looksLikeIdentifier reports whether a single ASCII token is an engine
// identifier (snake_case, camelCase/PascalCase, short all-caps symbol) rather
// than a word; plain lowercase words stay because they can be UI labels.
func looksLikeIdentifier(t string) bool {
	if !asciiIdentifier.MatchString(t) {
		return false
	}
	if strings.Contains(t, "_") {
		return true
	}
	if strings.ToUpper(t) == t && len(t) <= 5 {
		return true
	}
	for i, r := range t {
		if i > 0 && unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// Parser handles GameMaker data.win builds whose text is compiled in.
type Parser struct{}

func New() *Parser { return &Parser{} }

func (p *Parser) Name() string { return "gamemaker" }

// Detect accepts a GameMaker build with a data.win (or *.win) database and no
// lang/ folder; lang/-based games stay with the generic parser, whose
// extraction round-trips through injection.
func (p *Parser) Detect(dir string) bool {
	if dataWinPath(dir) == "" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(dir, "lang")); err == nil && fi.IsDir() {
		return false
	}
	return true
}

// dataWinPath returns the first GameMaker data file in dir (data.win or *.win).
func dataWinPath(dir string) string {
	if fi, err := os.Stat(filepath.Join(dir, "data.win")); err == nil && !fi.IsDir() {
		return filepath.Join(dir, "data.win")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".win") {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

func (p *Parser) Extract(ctx context.Context, dir string) ([]model.TextEntry, *model.ExtractionStats, error) {
	start := time.Now()
	dataPath := dataWinPath(dir)
	if dataPath == "" {
		return nil, nil, errors.New("gamemaker: data.win not found")
	}
	raw, err := os.ReadFile(dataPath)
	if err != nil {
		return nil, nil, fmt.Errorf("gamemaker: read data.win: %w", err)
	}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	default:
	}

	strs, err := ParseSTRG(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("gamemaker: %w", err)
	}

	relPath, _ := filepath.Rel(dir, dataPath)
	now := time.Now()
	entries := make([]model.TextEntry, 0, len(strs))
	unique := make(map[string]bool, len(strs))
	words := 0
	for i, s := range strs {
		if !isGameText(s) {
			continue
		}
		entries = append(entries, model.TextEntry{
			ID:        fmt.Sprintf("%s:strg:%d", relPath, i),
			Source:    s,
			FilePath:  relPath,
			KeyPath:   fmt.Sprintf("strg:%d", i),
			Status:    model.StatusUntranslated,
			Context:   "GameMaker string table",
			UpdatedAt: now,
		})
		unique[s] = true
		words += len(strings.Fields(s))
	}

	stats := &model.ExtractionStats{
		TotalEntries: len(entries),
		UniqueTexts:  len(unique),
		TotalWords:   words,
		FilesScanned: 1,
		Duration:     time.Since(start),
	}
	return entries, stats, nil
}

// Inject is deliberately unsupported for compiled data.win builds.
func (p *Parser) Inject(ctx context.Context, sourceDir, outputDir string, entries []model.TextEntry) error {
	return errors.New("gamemaker: data.win injection is not supported (extraction only)")
}

// ParseSTRG returns every string of the GameMaker STRG chunk.
// Layout: "STRG" u32 chunkSize | u32 count | u32 pointers[count] | per string:
// u32 length + UTF-8 bytes (no terminator). Pointers are absolute file offsets.
func ParseSTRG(data []byte) ([]string, error) {
	sig := []byte("STRG")
	for off := 0; off+8 <= len(data); {
		j := bytes.Index(data[off:], sig)
		if j < 0 {
			break
		}
		pos := off + j
		if strs, err := strgAt(data, pos); err == nil {
			return strs, nil
		}
		off = pos + 4
	}
	return nil, errors.New("STRG chunk not found")
}

func strgAt(data []byte, pos int) ([]string, error) {
	if pos+8 > len(data) {
		return nil, errors.New("chunk header out of range")
	}
	chunkSize := int(binary.LittleEndian.Uint32(data[pos+4:]))
	q := pos + 8
	if q+4 > len(data) {
		return nil, errors.New("chunk payload out of range")
	}
	count := int(binary.LittleEndian.Uint32(data[q:]))
	if count <= 0 || count > 1<<20 {
		return nil, fmt.Errorf("unreasonable string count %d", count)
	}
	if chunkSize > 0 && chunkSize < 4+4*count {
		return nil, errors.New("chunk smaller than its pointer table")
	}
	if q+4+4*count > len(data) {
		return nil, errors.New("pointer table out of range")
	}
	out := make([]string, 0, count)
	bad := 0
	for i := 0; i < count; i++ {
		ptr := int(binary.LittleEndian.Uint32(data[q+4+4*i:]))
		if ptr+4 > len(data) {
			bad++
			continue
		}
		l := int(binary.LittleEndian.Uint32(data[ptr:]))
		if l < 0 || l > 1<<17 || ptr+4+l > len(data) {
			bad++
			continue
		}
		out = append(out, string(data[ptr+4:ptr+4+l]))
	}
	if bad > count/8 || len(out) < 2 {
		return nil, fmt.Errorf("implausible string table (%d bad of %d)", bad, count)
	}
	return out, nil
}

// isGameText filters engine symbols, resource keys and operator soup.
func isGameText(s string) bool {
	t := strings.TrimSpace(s)
	if len(t) < 2 || !utf8.ValidString(t) {
		return false
	}
	for _, r := range t {
		if r < 0x20 && r != '\n' && r != '\t' && r != '\r' {
			return false
		}
	}
	// Engine-internal arrays and GML symbols.
	if strings.HasPrefix(t, "@@") || strings.HasPrefix(t, "gml_") {
		return false
	}
	if looksLikeIdentifier(t) {
		return false
	}
	return true
}
