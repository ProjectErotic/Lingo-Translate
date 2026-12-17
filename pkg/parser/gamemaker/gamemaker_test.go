package gamemaker

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// buildFakeDataWin lays out a minimal data.win: FORM/GEN8 header, then one
// STRG chunk with a pointer table of absolute string offsets.
func buildFakeDataWin(strs []string) []byte {
	header := []byte("FORM\x00\x00\x00\x00GEN8\x00\x00\x00\x00")
	var body bytes.Buffer
	body.WriteString("STRG")
	body.Write(make([]byte, 4)) // chunk size, patched below
	count := len(strs)
	_ = binary.Write(&body, binary.LittleEndian, uint32(count))
	ptrPos := body.Len()
	body.Write(make([]byte, 4*count))
	ptrs := make([]uint32, count)
	for i, s := range strs {
		ptrs[i] = uint32(len(header) + body.Len())
		_ = binary.Write(&body, binary.LittleEndian, uint32(len(s)))
		body.WriteString(s)
	}
	full := append(header, body.Bytes()...)
	binary.LittleEndian.PutUint32(full[len(header)+4:], uint32(body.Len()-8))
	for i, p := range ptrs {
		binary.LittleEndian.PutUint32(full[len(header)+ptrPos+4*i:], p)
	}
	return full
}

func TestParseSTRG(t *testing.T) {
	want := []string{"It's the key!!", "param_sprite_amount", "READY!", "Trancado... vou ter que\nachar a chave."}
	got, err := ParseSTRG(buildFakeDataWin(want))
	if err != nil {
		t.Fatalf("ParseSTRG: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d strings, want %d: %q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("string %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestExtractFiltersIdentifiers(t *testing.T) {
	dir := t.TempDir()
	raw := buildFakeDataWin([]string{
		"@@array@@", "param_num_particles", "BuyBtn", "gml_Script_foo",
		"It's the key!!", "Play",
	})
	if err := os.WriteFile(filepath.Join(dir, "data.win"), raw, 0644); err != nil {
		t.Fatal(err)
	}
	p := New()
	if !p.Detect(dir) {
		t.Fatal("Detect = false for data.win without lang/")
	}
	entries, stats, err := p.Extract(context.Background(), dir)
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		got[e.Source] = true
	}
	for _, want := range []string{"It's the key!!", "Play"} {
		if !got[want] {
			t.Errorf("missing %q in extracted entries %v", want, got)
		}
	}
	for _, bad := range []string{"@@array@@", "param_num_particles", "BuyBtn", "gml_Script_foo"} {
		if got[bad] {
			t.Errorf("identifier %q leaked into entries", bad)
		}
	}
	if stats.TotalEntries != len(entries) {
		t.Errorf("stats.TotalEntries = %d, entries = %d", stats.TotalEntries, len(entries))
	}
}

func TestDetectSkipsLangGames(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "data.win"), buildFakeDataWin([]string{"a b"}), 0644)
	_ = os.Mkdir(filepath.Join(dir, "lang"), 0755)
	if New().Detect(dir) {
		t.Error("Detect = true when lang/ exists (generic parser owns those games)")
	}
}
