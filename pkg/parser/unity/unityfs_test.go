package unity

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestLZ4BlockDecode(t *testing.T) {
	// Literal-only block: token 0xB0 (litLen 11, no match) + "hello world".
	lit := append([]byte{0xB0}, []byte("hello world")...)
	out, err := lz4BlockDecode(lit, 11)
	if err != nil || string(out) != "hello world" {
		t.Fatalf("literal block: %q, %v", out, err)
	}

	// Sequence with overlap: literals "abc", offset 3, matchLen 6 → "abcabcabc".
	// token 0x32 = litLen 3, matchLen 6-4=2; then literals, offset LE 3.
	rep := []byte{0x32, 'a', 'b', 'c', 0x03, 0x00}
	out, err = lz4BlockDecode(rep, 9)
	if err != nil || string(out) != "abcabcabc" {
		t.Fatalf("overlap block: %q, %v", out, err)
	}

	if _, err := lz4BlockDecode([]byte{0x10, 'a', 0x00, 0x00}, 1); err == nil {
		t.Error("expected error for out-of-range match offset")
	}
}

// buildFakeUnityFS wraps one uncompressed block (compression 0) holding payload.
func buildFakeUnityFS(payload []byte) []byte {
	var b bytes.Buffer
	b.WriteString(unityFSMagic)
	_ = binary.Write(&b, binary.BigEndian, uint32(8)) // header version
	b.WriteString("5.x.x\x00")
	b.WriteString("2022.3.0f1\x00")
	_ = binary.Write(&b, binary.BigEndian, uint64(0)) // total size (unused)

	var info bytes.Buffer
	info.Write(make([]byte, 16)) // md5
	_ = binary.Write(&info, binary.BigEndian, uint32(1))
	_ = binary.Write(&info, binary.BigEndian, uint32(len(payload)))
	_ = binary.Write(&info, binary.BigEndian, uint32(len(payload)))
	_ = binary.Write(&info, binary.BigEndian, uint16(0)) // no compression
	_ = binary.Write(&info, binary.BigEndian, uint32(1)) // 1 node
	_ = binary.Write(&info, binary.BigEndian, int64(0))
	_ = binary.Write(&info, binary.BigEndian, int64(len(payload)))
	_ = binary.Write(&info, binary.BigEndian, uint32(4))
	info.WriteString("test\x00")

	_ = binary.Write(&b, binary.BigEndian, uint32(info.Len()))
	_ = binary.Write(&b, binary.BigEndian, uint32(info.Len()))
	_ = binary.Write(&b, binary.BigEndian, uint32(0x80)) // blocksInfo at end
	b.Write(payload)
	b.Write(info.Bytes())
	return b.Bytes()
}

func TestReadUnityFSBlocks(t *testing.T) {
	payload := make([]byte, 64)
	copy(payload, "hello world")
	blocks, err := readUnityFSBlocks(buildFakeUnityFS(payload))
	if err != nil {
		t.Fatalf("readUnityFSBlocks: %v", err)
	}
	if len(blocks) != 1 || !bytes.Equal(blocks[0], payload) {
		t.Fatalf("got %d blocks, first=%q", len(blocks), blocks)
	}
	if _, err := readUnityFSBlocks([]byte("not a bundle")); err == nil {
		t.Error("expected error on non-UnityFS input")
	}
}
