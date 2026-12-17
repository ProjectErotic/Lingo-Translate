package godot

// Real-game extraction for exported Godot projects: read the .pck, decode
// compiled scripts (.gdc) and pull translatable strings out of string
// constants; also scan binary resources (.scn/.res) for encoded string
// variants. res:// paths and engine-internal strings are skipped.

import (
	"context"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"lingo-translate/pkg/model"
)

var (
	gdResPath   = regexp.MustCompile(`^(res|uid)://`)
	gdLooksCode = regexp.MustCompile(`^[\[\]{}().,%*/+=<>!&|:;@#$\\^-]*$`)
	// Single ASCII token = candidate identifier (BuyBtn, snake_case keys).
	gdIdentifier = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	// Godot property path (modulate:a, position:y).
	gdPropertyPath = regexp.MustCompile(`^[a-z0-9_]+:[a-z0-9_]+$`)
	// binary resources (.res) only — .scn scene dumps are node/property
	// serializations: their strings are node names and paths, never player
	// text, and the injector never rewrites .scn anyway.
	binaryTextExts = map[string]bool{".res": true}
)

func (p *Parser) extractPck(ctx context.Context, pckPath string) ([]model.TextEntry, *model.ExtractionStats, error) {
	startTime := time.Now()
	entriesRef, read, err := ReadPck(pckPath)
	if err != nil {
		return nil, nil, err
	}
	unique := map[string]int{}
	var entries []model.TextEntry
	filesScanned := 0

	add := func(file, key, text, ctxKind string) {
		if text == "" || !isGameText(text) {
			return
		}
		unique[text]++
		entries = append(entries, model.TextEntry{
			ID:        fmt.Sprintf("%s:%s", file, key),
			Source:    text,
			FilePath:  file,
			KeyPath:   key,
			Status:    model.StatusUntranslated,
			Context:   ctxKind,
			UpdatedAt: time.Now(),
		})
	}

	for _, e := range entriesRef {
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		default:
		}
		ext := strings.ToLower(filepath.Ext(e.Path))
		name := filepath.Base(e.Path)
		switch {
		case ext == ".gdc" || ext == ".gdsc":
			filesScanned++
			raw, err := read(e)
			if err != nil {
				continue
			}
			g, err := DecodeGDC(raw)
			if err != nil {
				continue
			}
			for i, c := range g.Constants {
				if c.Type == vpString || c.Type == vpStringName {
					add(name, fmt.Sprintf("const:%d", i), c.Str, "GDScript constant")
				}
			}
		case binaryTextExts[ext]:
			filesScanned++
			raw, err := read(e)
			if err != nil {
				continue
			}
			scanBinaryStrings(raw, func(off int, s string) {
				add(name, fmt.Sprintf("var:%x", off), s, "Scene string")
			})
		}
	}

	// Deduplicate by source text: one workspace row per unique string, keyed
	// to the first file that carried it.
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	seen := map[string]bool{}
	var out []model.TextEntry
	totalWords := 0
	for _, e := range entries {
		if seen[e.Source] {
			continue
		}
		seen[e.Source] = true
		totalWords += len(strings.Fields(e.Source))
		out = append(out, e)
	}

	stats := &model.ExtractionStats{
		TotalEntries: len(out),
		UniqueTexts:  len(out),
		TotalWords:   totalWords,
		FilesScanned: filesScanned,
		Duration:     time.Since(startTime),
	}
	return out, stats, nil
}

// isGameText filters engine-internal strings so they don't reach the workspace.
func isGameText(s string) bool {
	t := strings.TrimSpace(s)
	if len(t) < 2 || !utf8.ValidString(t) {
		return false // invalid UTF-8 = binary resource noise
	}
	// Dev log lines and concatenation fragments.
	if strings.HasPrefix(t, "[") || strings.HasPrefix(t, "|") {
		return false
	}
	if gdResPath.MatchString(t) {
		return false
	}
	if strings.HasPrefix(t, "uid://") || strings.HasPrefix(t, "class_name") {
		return false
	}
	// Pure punctuation / operator soup = engine syntax, not text.
	if gdLooksCode.MatchString(t) {
		return false
	}
	// Must contain a real letter or digit (Thai/Japanese/etc included).
	hasAlnum := false
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlnum = true
			break
		}
	}
	if !hasAlnum {
		return false
	}
	// printf-style format strings are code.
	if strings.Count(t, "%") >= 2 {
		return false
	}
	// Single ASCII tokens (identifiers, node names, snake_case keys) are code.
	// Plain lowercase words stay: they are just as often UI labels ("Play").
	if !strings.ContainsAny(t, " \n") && (looksLikeIdentifier(t) || gdPropertyPath.MatchString(t)) {
		return false
	}
	return true
}

// looksLikeIdentifier reports whether a single ASCII token is an engine
// identifier rather than a word: snake_case, camelCase/PascalCase, or a short
// all-caps symbol (SFX, HP).
func looksLikeIdentifier(t string) bool {
	if !gdIdentifier.MatchString(t) {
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

// scanBinaryStrings walks a binary resource buffer and calls visit for every
// encoded String variant that looks like game text.
func scanBinaryStrings(data []byte, visit func(off int, s string)) {
	for i := 0; i+8 <= len(data); i += 4 {
		hdr := leU32(data, i)
		if hdr&0xFF != vpString {
			continue
		}
		n := int(int32(leU32(data, i+4)))
		if n <= 0 || n > 1<<20 || i+8+n > len(data) {
			continue
		}
		pad := (4 - n%4) % 4
		if i+8+n+pad > len(data) {
			continue
		}
		good := true
		for j := 0; j < pad; j++ {
			if data[i+8+n+j] != 0 {
				good = false
				break
			}
		}
		if !good {
			continue
		}
		s := string(data[i+8 : i+8+n])
		if !isGameText(s) {
			continue
		}
		visit(i, s)
	}
}

// patchBinaryStrings rewrites string variants in a binary resource using the
// given map, preserving length+padding by only replacing equal-or-shorter
// targets padded with NUL... but Godot strings carry explicit lengths, so we
// can write a different-length string cleanly (header length + realign pad).
// Returns the new buffer, or nil when nothing changed.
func patchBinaryStrings(data []byte, repl map[string]string) []byte {
	type edit struct {
		start, end int
		newEnc     []byte
	}
	var edits []edit
	for i := 0; i+8 <= len(data); i += 4 {
		hdr := leU32(data, i)
		if hdr&0xFF != vpString {
			continue
		}
		n := int(int32(leU32(data, i+4)))
		if n <= 0 || n > 1<<20 || i+8+n > len(data) {
			continue
		}
		pad := (4 - n%4) % 4
		if i+8+n+pad > len(data) {
			continue
		}
		s := string(data[i+8 : i+8+n])
		tgt, ok := repl[s]
		if !ok || tgt == s {
			continue
		}
		tpad := (4 - len(tgt)%4) % 4
		enc := make([]byte, 0, 8+len(tgt)+tpad)
		enc = append(enc, data[i:i+8]...)
		binary.LittleEndian.PutUint32(enc[4:], uint32(len(tgt)))
		enc = append(enc, tgt...)
		enc = append(enc, make([]byte, tpad)...)
		edits = append(edits, edit{i, i + 8 + n + pad, enc})
	}
	if len(edits) == 0 {
		return nil
	}
	out := make([]byte, 0, len(data)+64)
	last := 0
	for _, e := range edits {
		out = append(out, data[last:e.start]...)
		out = append(out, e.newEnc...)
		last = e.end
	}
	out = append(out, data[last:]...)
	return out
}
